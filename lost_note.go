package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
)

// The note in the message of a write whose connection was lost after its
// request went out: what the API may have done, and what to do now. Each
// write carries a tag that picks the sentence; the words are the same in the
// Python, TypeScript and Go SDKs.

// noteKind is the kind of write a lostNote describes. The zero value is
// noteOther, so a write without a tag never gets a sentence that says it is
// safe to send again.
type noteKind uint8

const (
	noteOther noteKind = iota
	noteCreate
	noteUpdate
	noteDelete
	noteBilledAudio
	noteBilledTranscript
	noteKeyed
)

// lostNote is the tag of one write.
type lostNote struct {
	kind noteKind
	// noun and plural name the object a create makes.
	noun, plural string
}

// created is the tag of a write that makes a new object with a new id, so
// that sending it twice makes two.
func created(noun, plural string) lostNote {
	return lostNote{kind: noteCreate, noun: noun, plural: plural}
}

var (
	// updated: the same request twice gives the same result.
	updated = lostNote{kind: noteUpdate}
	// deleted: the first answers 2xx, the second 404.
	deleted = lostNote{kind: noteDelete}
	// billedAudio and billedTranscript: TTS and ASR, which a resend may bill twice.
	billedAudio      = lostNote{kind: noteBilledAudio}
	billedTranscript = lostNote{kind: noteBilledTranscript}
	// keyed: placed once per Idempotency-Key within 24 hours.
	keyed = lostNote{kind: noteKeyed}
	// other: anything else, and anything not tested against the API.
	other = lostNote{kind: noteOther}
)

// sentence is the note for a write to method path, where path is the path
// template, such as "/v1/agent/agents/{agent_id}/clone". callerKey is
// whether the caller gave the idempotency key; without it a keyed write
// says what other writes say, as the caller does not know the key.
func (n lostNote) sentence(method, path string, callerKey bool) string {
	switch n.kind {
	case noteCreate:
		if n.noun != "" && n.plural != "" {
			return fmt.Sprintf("The API may have created the %s: list your %s before you create it again, or you may get two.",
				n.noun, n.plural)
		}
	case noteUpdate:
		return "The API may have applied the change; sending it again is safe."
	case noteDelete:
		return "It may already be deleted; sending it again is safe, and returns 404 if it was."
	case noteBilledAudio:
		return "The API may have generated the audio; sending it again is safe, but may bill it twice."
	case noteBilledTranscript:
		return "The API may have transcribed the audio; sending it again is safe, but may bill it twice."
	case noteKeyed:
		if callerKey {
			if path == "/v1/agent/campaigns" {
				return "Send it again with the same idempotency key and body within 24 hours: the API returns the campaign already created."
			}
			return "Send it again with the same idempotency key within 24 hours: the API places the call once per key in that time."
		}
	}
	return fmt.Sprintf("The API may have processed %s %s: check before you send it again.", method, path)
}

// agentWriteNotes is the tag of every write of client.Agents, by
// operation.endpoint(). A write missing here gets the other sentence; a test
// fails when a write of the generated services is missing or an entry names
// no write.
//
// Campaigns, do-not-call and session deletion follow the API reference.
// The other tags come from sending the same request twice. An update gave
// the same result twice, a delete 2xx then 404, a create two objects.
// Folder creates answer 409 to a second folder of the same name, and
// Tests.Detach answers 204 twice, so they are other.
var agentWriteNotes = map[string]lostNote{
	// Agents. DataRetention.Update sent again keeps the same setting, though
	// the rescheduled count in its answer can differ.
	"POST /v1/agent/agents":                                               created("agent", "agents"), // Agents.Create
	"PATCH /v1/agent/agents/{agent_id}":                                   updated,                    // Agents.Update
	"DELETE /v1/agent/agents/{agent_id}":                                  deleted,                    // Agents.Delete
	"POST /v1/agent/agents/{agent_id}/clone":                              other,                      // Agents.Clone
	"POST /v1/agent/agents/{agent_id}/llm/custom/test":                    other,                      // Agents.TestCustomLLM
	"POST /v1/agent/agents/{agent_id}/publish":                            other,                      // Agents.Publish
	"PATCH /v1/agent/agents/{agent_id}/config":                            updated,                    // Agents.Config.Update
	"PUT /v1/agent/agents/{agent_id}/data-retention":                      updated,                    // Agents.DataRetention.Update
	"PATCH /v1/agent/agents/{agent_id}/versions/{version_number}":         updated,                    // Agents.Versions.Update
	"POST /v1/agent/agents/{agent_id}/versions/{version_number}/rollback": other,                      // Agents.Versions.Rollback

	// Calls and sessions
	"POST /v1/agent/phone-calls":                          keyed,   // Agents.Calls.Create
	"POST /v1/agent/sessions":                             other,   // Agents.Sessions.Create
	"POST /v1/agent/sessions/{session_id}/end":            other,   // Agents.Sessions.End
	"POST /v1/agent/sessions/{session_id}/listen":         other,   // Agents.Sessions.Listen
	"POST /v1/agent/sessions/{session_id}/analysis/rerun": other,   // Agents.Sessions.RerunAnalysis
	"POST /v1/agent/sessions/delete":                      updated, // Agents.Sessions.Delete

	// Campaigns and contacts. Update is other: an outcome sent without its id is
	// a new one each time, so a second send turns the contacts sorted in between
	// into "other", and sorting them again is charged. RejudgeOutcomes is other:
	// it charges, and a second send that finds nothing left to sort answers 0
	// calls, not what the first one charged. Contacts.Delete is other: a contact
	// on a call is removed when the call ends and a removed contact stays listed,
	// so a second send may not answer 404.
	"POST /v1/agent/campaigns":                                       keyed,   // Agents.Campaigns.Create
	"PATCH /v1/agent/campaigns/{campaign_id}":                        other,   // Agents.Campaigns.Update
	"DELETE /v1/agent/campaigns/{campaign_id}":                       deleted, // Agents.Campaigns.Delete
	"POST /v1/agent/campaigns/{campaign_id}/start":                   updated, // Agents.Campaigns.Start
	"POST /v1/agent/campaigns/{campaign_id}/pause":                   other,   // Agents.Campaigns.Pause
	"POST /v1/agent/campaigns/{campaign_id}/resume":                  other,   // Agents.Campaigns.Resume
	"POST /v1/agent/campaigns/{campaign_id}/stop":                    other,   // Agents.Campaigns.Stop
	"POST /v1/agent/campaigns/{campaign_id}/outcomes/rejudge":        other,   // Agents.Campaigns.RejudgeOutcomes
	"POST /v1/agent/campaigns/{campaign_id}/contacts":                updated, // Agents.Campaigns.Contacts.Add
	"DELETE /v1/agent/campaigns/{campaign_id}/contacts":              other,   // Agents.Campaigns.Contacts.Clear
	"DELETE /v1/agent/campaigns/{campaign_id}/contacts/{contact_id}": other,   // Agents.Campaigns.Contacts.Delete

	// Do-not-call list. Remove is other: a number put back on the list in
	// between would come off it again.
	"POST /v1/agent/do-not-call":              updated, // Agents.DoNotCall.Add
	"POST /v1/agent/do-not-call/remove":       other,   // Agents.DoNotCall.Remove
	"DELETE /v1/agent/do-not-call/{entry_id}": deleted, // Agents.DoNotCall.Delete

	// Knowledge. Refresh is not safe to repeat blindly: each one reads the page
	// again, and a page that changed in between becomes a new revision, which
	// configs that follow the newest revision pick up. Sources.Update sent again
	// keeps the same source. On an active schedule the same RefreshFrequency
	// again leaves next_refresh_at unchanged (tested against the live API).
	// Setting it also resumes a schedule paused after five failed reads
	// (next_refresh_at null), per the API reference: a repeat finds it already
	// resumed.
	"POST /v1/agent/knowledge-folders":                     other,                                            // Agents.Knowledge.Folders.Create
	"PATCH /v1/agent/knowledge-folders/{folder_id}":        updated,                                          // Agents.Knowledge.Folders.Update
	"DELETE /v1/agent/knowledge-folders/{folder_id}":       deleted,                                          // Agents.Knowledge.Folders.Delete
	"POST /v1/agent/knowledge-sources":                     created("knowledge source", "knowledge sources"), // Agents.Knowledge.Sources.Create
	"PATCH /v1/agent/knowledge-sources/{source_id}":        updated,                                          // Agents.Knowledge.Sources.Update
	"DELETE /v1/agent/knowledge-sources/{source_id}":       deleted,                                          // Agents.Knowledge.Sources.Delete
	"POST /v1/agent/knowledge-sources/{source_id}/refresh": other,                                            // Agents.Knowledge.Sources.Refresh

	// Tools
	"POST /v1/agent/tools":                                     created("tool", "tools"), // Agents.Tools.Create
	"PATCH /v1/agent/tools/{tool_id}":                          updated,                  // Agents.Tools.Update
	"DELETE /v1/agent/tools/{tool_id}":                         deleted,                  // Agents.Tools.Delete
	"POST /v1/agent/tools/{tool_id}/test":                      other,                    // Agents.Tools.Test
	"DELETE /v1/agent/tools/{tool_id}/signing-secret":          other,                    // Agents.Tools.DeleteSigningSecret
	"POST /v1/agent/tools/{tool_id}/signing-secret/rotate":     other,                    // Agents.Tools.RotateSigningSecret
	"DELETE /v1/agent/tools/{tool_id}/signing-secret/previous": other,                    // Agents.Tools.DeletePreviousSigningSecret

	// Tests
	"POST /v1/agent/tests":                                            created("test", "tests"), // Agents.Tests.Create
	"PATCH /v1/agent/tests/{test_id}":                                 updated,                  // Agents.Tests.Update
	"DELETE /v1/agent/tests/{test_id}":                                deleted,                  // Agents.Tests.Delete
	"PUT /v1/agent/agents/{agent_id}/tests/{test_id}":                 updated,                  // Agents.Tests.Attach
	"DELETE /v1/agent/agents/{agent_id}/tests/{test_id}":              other,                    // Agents.Tests.Detach
	"POST /v1/agent/agents/{agent_id}/tests/run":                      other,                    // Agents.Tests.Batches.Create
	"PATCH /v1/agent/agents/{agent_id}/test-batches/{batch_id}":       other,                    // Agents.Tests.Batches.Update
	"POST /v1/agent/agents/{agent_id}/test-batches/{batch_id}/cancel": other,                    // Agents.Tests.Batches.Cancel
	"POST /v1/agent/test-folders":                                     other,                    // Agents.Tests.Folders.Create
	"PATCH /v1/agent/test-folders/{folder_id}":                        updated,                  // Agents.Tests.Folders.Update
	"DELETE /v1/agent/test-folders/{folder_id}":                       deleted,                  // Agents.Tests.Folders.Delete
	"PATCH /v1/agent/test-settings":                                   other,                    // Agents.Tests.Settings.Update

	// Background sounds
	"POST /v1/agent/background-sounds":              created("background sound", "background sounds"), // Agents.BackgroundSounds.Create
	"DELETE /v1/agent/background-sounds/{asset_id}": deleted,                                          // Agents.BackgroundSounds.Delete

	// Disclosure clips
	"POST /v1/agent/disclosure-clips":              created("disclosure clip", "disclosure clips"), // Agents.DisclosureClips.Create
	"DELETE /v1/agent/disclosure-clips/{asset_id}": deleted,                                        // Agents.DisclosureClips.Delete

	// Integrations, phone numbers, WhatsApp accounts
	"POST /v1/agent/integration-connections":                                     other, // Agents.Integrations.Connections.Create
	"PATCH /v1/agent/integration-connections/{connection_id}":                    other, // Agents.Integrations.Connections.Update
	"DELETE /v1/agent/integration-connections/{connection_id}":                   other, // Agents.Integrations.Connections.Delete
	"PUT /v1/agent/integration-connections/{connection_id}/agents/{agent_id}":    other, // Agents.Integrations.Connections.Attach
	"DELETE /v1/agent/integration-connections/{connection_id}/agents/{agent_id}": other, // Agents.Integrations.Connections.Detach
	"PUT /v1/agent/integration-connections/{connection_id}/credentials":          other, // Agents.Integrations.Connections.UpdateCredentials
	"POST /v1/agent/phone-numbers":                                               other, // Agents.PhoneNumbers.Create
	"PATCH /v1/agent/phone-numbers/{phone_number_id}":                            other, // Agents.PhoneNumbers.Update
	"DELETE /v1/agent/phone-numbers/{phone_number_id}":                           other, // Agents.PhoneNumbers.Delete
	"PUT /v1/agent/phone-numbers/{phone_number_id}/sip-config":                   other, // Agents.PhoneNumbers.UpdateSIPConfig
	"POST /v1/agent/whatsapp-accounts":                                           other, // Agents.WhatsAppAccounts.Create
	"DELETE /v1/agent/whatsapp-accounts/{account_id}":                            other, // Agents.WhatsAppAccounts.Delete
}

// lostNote is the note of a write of client.Agents or Client.Request,
// with its leading ". ". A write of Client.Request is always other.
func (a *attempt) lostNote() string {
	op := a.op
	note := other
	if !op.custom {
		note = agentWriteNotes[op.endpoint()]
	}
	return ". " + note.sentence(op.method, op.path, a.callerKey())
}

// callerKey is whether the caller gave the idempotency key, in
// RequestOptions.IdempotencyKey or as an Idempotency-Key header, rather than
// the SDK making one.
func (a *attempt) callerKey() bool {
	if a.options.idempotencyKey.IsSet() {
		return true
	}
	for k := range a.options.headers {
		if http.CanonicalHeaderKey(k) == "Idempotency-Key" {
			return true
		}
	}
	return false
}

// writeNote follows one write sent with net/http (TTS, ASR, voices): it
// records whether the request's headers were written, so that a failed call
// says what the API may have done only when the request may have left, not
// when the connection never opened (refused, host not found, TLS handshake,
// proxy).
type writeNote struct {
	ctx          context.Context // the caller's
	method, path string
	note         lostNote
	written      atomic.Bool
}

// traceWrite returns req with a trace that records the write, next to any
// trace already in its context, and the writeNote. path is the path
// template, such as "/model/{voice_id}".
func traceWrite(req *http.Request, path string, note lostNote) (*http.Request, *writeNote) {
	w := &writeNote{ctx: req.Context(), method: req.Method, path: path, note: note}
	ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		WroteHeaders: func() { w.written.Store(true) },
	})
	return req.WithContext(ctx), w
}

// text is the note to put at the end of the message of a call that got no
// complete answer, with its leading ". "; "" when no request was written,
// when the caller canceled the call or its deadline passed, and for a nil
// writeNote (a read).
func (w *writeNote) text() string {
	if w == nil || !w.written.Load() || w.ctx.Err() != nil {
		return ""
	}
	return ". " + w.note.sentence(w.method, w.path, false)
}

// withNote returns err, the *url.Error of a failed http.Client.Do, with the
// note at the end of its message. The *url.Error stays the same type with
// the same Op and URL; its Err is wrapped in a notedError, which unwraps to
// it, so errors.Is and errors.As find what they found before.
func (w *writeNote) withNote(err error) error {
	note := w.text()
	if note == "" {
		return err
	}
	var ue *url.Error
	if !errors.As(err, &ue) || ue != err {
		return err
	}
	cp := *ue
	cp.Err = noted(ue.Err, note)
	return &cp
}

// noted returns err with note added to its message. The wrapper has
// Timeout and Temporary only when err is a net.Error, so that it answers
// errors.As and url.Error's methods of the same names as err did.
func noted(err error, note string) error {
	n := notedError{err: err, note: note}
	if _, ok := err.(net.Error); ok {
		return &notedNetError{n}
	}
	return &n
}

// notedError is an error with a note added to its message.
type notedError struct {
	err  error
	note string
}

func (e *notedError) Error() string { return e.err.Error() + e.note }
func (e *notedError) Unwrap() error { return e.err }

// notedNetError is a notedError of a net.Error.
type notedNetError struct{ notedError }

func (e *notedNetError) Timeout() bool { return e.err.(net.Error).Timeout() }

// Temporary keeps the wrapped error's answer; url.Error.Temporary asks it.
func (e *notedNetError) Temporary() bool { return e.err.(net.Error).Temporary() } //nolint:staticcheck // kept as the wrapped error has it
