package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestEdges(t *testing.T) {
	defer func(saved func() time.Time) { now = saved }(now)
	now = func() time.Time { return time.Unix(1796741400, 0) }
	signed := func(body, contentType string) http.Header {
		mac := hmac.New(sha256.New, []byte("x"))
		mac.Write([]byte("1796741400." + body))
		header := http.Header{}
		header.Set(SignatureHeader, "t=1796741400,v1="+hex.EncodeToString(mac.Sum(nil)))
		if contentType != "" {
			header.Set("Content-Type", contentType)
		}
		return header
	}
	notText := "{\"event\":\"call.ended\",\"x\":\"\xff\"}"
	var payload *PayloadError
	if _, err := Unwrap([]byte(notText), signed(notText, ""), "x"); !errors.As(err, &payload) || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("Unwrap: %v", err)
	}
	for _, contentType := range []string{"", "text/plain"} {
		if _, err := Verify([]byte(notText), signed(notText, contentType), "x"); !errors.As(err, &payload) {
			t.Errorf("Verify %q: %v", contentType, err)
		}
	}
	if body, err := Verify([]byte("order 7"), signed("order 7", "text/plain"), "x"); err != nil || string(body) != "order 7" {
		t.Errorf("Verify text: %q %v", body, err)
	}
	upper := signed("{}", "")
	upper.Set(SignatureHeader, strings.ToUpper(upper.Get(SignatureHeader)[:0])+"t=1796741400,v1="+strings.Repeat("A", 64))
	var signature *SignatureError
	if _, err := Verify([]byte("{}"), upper, "x"); !errors.As(err, &signature) || err.Error() == "" {
		t.Errorf("an uppercase signature: %v", err)
	}
	(&SignatureError{}).IsFishAudioError()
	(&PayloadError{}).IsFishAudioError()
	var fishErr interface{ IsFishAudioError() }
	for _, err := range []error{&SignatureError{"s"}, &PayloadError{"p"}} {
		if !errors.As(err, &fishErr) || err.Error() == "" {
			t.Errorf("%T is not a Fish Audio error", err)
		}
	}
}
