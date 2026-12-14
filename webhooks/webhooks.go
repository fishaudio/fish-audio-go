// Package webhooks verifies the requests Fish Audio sends to your server:
// webhooks (call.ended, call.analyzed, phone_call.dial_finished,
// call.llm_fallback), the inbound-call request (call.inbound), and
// webhook-tool requests. It needs no API key and no client.
//
//	func handle(w http.ResponseWriter, r *http.Request) {
//		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
//		body, err := io.ReadAll(r.Body)
//		…
//		event, err := webhooks.Unwrap(body, r.Header, os.Getenv("FISH_WEBHOOK_SECRET"))
//		var bad *webhooks.SignatureError
//		if errors.As(err, &bad) {
//			http.Error(w, "unauthorized", http.StatusUnauthorized)
//			return
//		}
//		...
//		switch {
//		case event.Payload.OfCallEnded != nil:
//			...
//		}
//	}
//
// Pass the raw body, as it arrived: the signature covers its exact bytes.
//
// The signature is the header X-Fish-Webhook-Signature: t=<unix seconds>,v1=<hex>,
// where hex is the lowercase hex of HMAC-SHA256 with the secret as key over
// "<t>." followed by the body. A test of your handler can sign a request the
// same way.
package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	fishaudio "github.com/fishaudio/fish-audio-go"
)

// SignatureHeader is the header that carries the signature.
const SignatureHeader = "X-Fish-Webhook-Signature"

// tolerance is how far the signed time may be from this server's clock.
const tolerance = 5 * time.Minute

// now is the receiver's clock; tests replace it.
var now = time.Now

// Kinds of event this version of the SDK has a type for. The platform can
// add events: ignore the ones you do not handle.
const (
	KindCallEnded             = "call.ended"
	KindCallAnalyzed          = "call.analyzed"
	KindPhoneCallDialFinished = "phone_call.dial_finished"
	KindCallLLMFallback       = "call.llm_fallback"
	KindCallInbound           = "call.inbound"
)

// Event is a verified webhook or inbound-call request.
type Event struct {
	// Kind is the event's name, the payload's "event", such as "call.ended".
	Kind string
	// Payload is the body. For a Kind this version of the SDK has a type
	// for, that field of it is set; for any other, none is, and
	// Payload.RawJSON() has the body.
	Payload fishaudio.WebhookPayload
}

// SignatureError is a request that is not proven to come from Fish Audio:
// the signature is missing, malformed or wrong, or its time is more than 5
// minutes off this server's clock. Do not use the request; answer 401.
type SignatureError struct{ Message string }

func (e *SignatureError) Error() string { return e.Message }

// IsFishAudioError marks it as an error of the SDK.
func (e *SignatureError) IsFishAudioError() {}

// PayloadError is a request whose signature is right but whose body is not
// what the function reads: not JSON, or for Unwrap not an event.
type PayloadError struct{ Message string }

func (e *PayloadError) Error() string { return e.Message }

// IsFishAudioError marks it as an error of the SDK.
func (e *PayloadError) IsFishAudioError() {}

// Unwrap verifies a webhook or an inbound-call request and returns its
// event. secrets is the signing secret of the endpoint, or the new and the
// old one while you rotate it: one of them must match.
//
// It returns a *SignatureError when the request is not proven to come from
// Fish Audio, a *PayloadError when the signature is right but the body is
// not an event, and another error when no secret, or a blank one, is given.
func Unwrap(body []byte, header http.Header, secrets ...string) (Event, error) {
	raw, err := verified(body, header, secrets)
	if err != nil {
		return Event{}, err
	}
	if err := checkText(raw); err != nil {
		return Event{}, err
	}
	var head map[string]json.RawMessage
	if json.Unmarshal(raw, &head) != nil || head == nil {
		return Event{}, &PayloadError{"The signature is right, but the body is not a JSON object. " +
			"For a webhook-tool request, use Verify and check the tool's body template and content type."}
	}
	var kind string
	if name := head["event"]; len(name) == 0 || name[0] != '"' || json.Unmarshal(name, &kind) != nil {
		return Event{}, &PayloadError{`The signature is right, but the body is not an event: it has no "event" name. ` +
			"For a webhook-tool request, use Verify."}
	}
	var payload fishaudio.WebhookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Event{}, &PayloadError{"The signature is right, but the body is not an event: " + err.Error()}
	}
	return Event{Kind: kind, Payload: payload}, nil
}

// Verify verifies a webhook-tool request and returns its body, to decode
// into your own type: the body is what the tool's template makes. When the
// request's Content-Type is JSON (or there is none), the body must be JSON or
// empty. A GET request has no body: pass nil.
//
// The signature covers the body only, not the URL or the method: a value
// the tool puts in the URL is not protected by it.
//
// The errors are those of Unwrap.
func Verify(body []byte, header http.Header, secrets ...string) ([]byte, error) {
	raw, err := verified(body, header, secrets)
	if err != nil || len(raw) == 0 {
		return raw, err
	}
	mediaType, _, _ := mime.ParseMediaType(headerValue(header, "Content-Type"))
	if mediaType == "" || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		if err := checkText(raw); err != nil {
			return nil, err
		}
		if !json.Valid(raw) {
			return nil, &PayloadError{"The signature is right, but the body is not the JSON its Content-Type says. " +
				"Check the tool's body template and content type."}
		}
	} else if err := checkText(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func checkText(raw []byte) error {
	if !utf8.Valid(raw) {
		return &PayloadError{"The signature is right, but the body is not UTF-8 text."}
	}
	return nil
}

// verified returns a copy of body once its signature is proven right.
func verified(body []byte, header http.Header, secrets []string) ([]byte, error) {
	if len(secrets) == 0 {
		return nil, errors.New("webhooks: no secret. Pass the signing secret of this endpoint or tool; " +
			"if it comes from an environment variable, check that it is set")
	}
	for _, s := range secrets {
		if strings.TrimSpace(s) == "" {
			return nil, errors.New("webhooks: a secret is empty. Pass the signing secret of this endpoint or tool; " +
				"if it comes from an environment variable, check that it is set")
		}
	}
	var values []string
	for k, v := range header {
		// Any spelling: a header map that was built by hand may not be
		// in canonical form.
		if strings.EqualFold(k, SignatureHeader) {
			values = append(values, v...)
		}
	}
	value := strings.Join(values, ",")
	if value == "" {
		return nil, &SignatureError{fmt.Sprintf("The request has no %s header. Fish Audio signs a request only "+
			"when the endpoint or tool has a signing secret.", SignatureHeader)}
	}
	var times, signatures []string
	for _, element := range strings.Split(value, ",") {
		element = strings.TrimSpace(element)
		if element == "t" || strings.HasPrefix(element, "t=") {
			times = append(times, strings.TrimPrefix(strings.TrimPrefix(element, "t"), "="))
		} else if v1, ok := strings.CutPrefix(element, "v1="); ok && isSignature(v1) {
			signatures = append(signatures, v1)
		}
	}
	if len(times) != 1 || !isTime(times[0]) || len(signatures) == 0 {
		return nil, &SignatureError{fmt.Sprintf("The %s header is malformed: expected t=<unix time>,v1=<hex>.", SignatureHeader)}
	}
	signed := make([]byte, 0, len(times[0])+1+len(body))
	signed = append(append(append(signed, times[0]...), '.'), body...)
	match := false
	for _, secret := range secrets {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(signed)
		expected := []byte(hex.EncodeToString(mac.Sum(nil)))
		for _, s := range signatures {
			if hmac.Equal([]byte(s), expected) {
				match = true
			}
		}
	}
	if !match {
		return nil, &SignatureError{"The signature does not match. Check that the secret is the one of this endpoint " +
			"or tool, and that body is the raw request body, not JSON that was parsed and serialized again."}
	}
	at, _ := strconv.ParseInt(times[0], 10, 64)
	if drift := now().Sub(time.Unix(at, 0)); drift > tolerance || drift < -tolerance {
		return nil, &SignatureError{"The request was signed more than 5 minutes from this server's time: " +
			"it is a replay, or the server's clock is wrong."}
	}
	return signed[len(times[0])+1:], nil
}

func isSignature(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isTime(s string) bool {
	if len(s) == 0 || len(s) > 12 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// headerValue is the first value of the header named name, in any spelling.
func headerValue(header http.Header, name string) string {
	if v := header.Get(name); v != "" {
		return v
	}
	for k, v := range header {
		if strings.EqualFold(k, name) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}
