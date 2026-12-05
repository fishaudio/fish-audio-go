package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// flushPause is how long a test leaves the text channel quiet: twice
// autoFlushDelay, so a flush that is due has been sent.
var flushPause = 2 * autoFlushDelay

// flushStep is one step of a producer: a chunk to send, or a pause.
type flushStep struct {
	text  string
	pause bool
}

// runFlushStream streams steps through StreamWebSocket to a local server and
// returns the events the server received after start, as "text:<text>",
// "flush" or "stop".
func runFlushStream(t *testing.T, opts *WebSocketOptions, steps []flushStep) []string {
	t.Helper()
	received := make(chan []string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("Upgrade error: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		var events []string
		defer func() { received <- events }()
		if _, _, err := conn.ReadMessage(); err != nil { // start
			return
		}
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg textEvent
			if err := msgpack.Unmarshal(data, &msg); err != nil {
				t.Errorf("unmarshal event: %v", err)
				return
			}
			switch msg.Event {
			case "text":
				events = append(events, "text:"+msg.Text)
			case "stop":
				events = append(events, "stop")
				finish, _ := msgpack.Marshal(wsResponse{Event: "finish", Reason: "stop"})
				_ = conn.WriteMessage(websocket.BinaryMessage, finish)
				return
			default:
				events = append(events, msg.Event)
			}
		}
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	textChan := make(chan string)
	if !hasPause(steps) {
		// All of it is waiting before the stream starts.
		textChan = make(chan string, len(steps))
		for _, step := range steps {
			textChan <- step.text
		}
		close(textChan)
		steps = nil
	}
	stream, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, opts)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	go func() {
		if steps == nil {
			return
		}
		for _, step := range steps {
			if step.pause {
				time.Sleep(flushPause)
				continue
			}
			textChan <- step.text
		}
		close(textChan)
	}()
	if _, err := stream.Collect(); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	select {
	case events := <-received:
		return events
	case <-time.After(wsEndTimeout):
		t.Fatal("server did not report its events")
		return nil
	}
}

func hasPause(steps []flushStep) bool {
	for _, step := range steps {
		if step.pause {
			return true
		}
	}
	return false
}

func checkEvents(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %q, want %q", got, want)
		}
	}
}

func TestStreamWebSocket_FlushIsSentInOrderAndNeverAsText(t *testing.T) {
	got := runFlushStream(t, nil, []flushStep{{text: "Hello "}, {text: Flush}, {text: "world"}})
	checkEvents(t, got, []string{"text:Hello ", "flush", "text:world", "stop"})
}

func TestStreamWebSocket_AutoFlushAfterSentenceAndPause(t *testing.T) {
	got := runFlushStream(t, nil, []flushStep{
		{text: "One moment."}, {pause: true}, {pause: true}, {text: "Here it is"},
	})
	checkEvents(t, got, []string{"text:One moment.", "flush", "text:Here it is", "stop"})
}

func TestStreamWebSocket_NoAutoFlushMidSentenceOrAfterNumber(t *testing.T) {
	for _, text := range []string{"Your flight leaves at nine", "3.", "3." + strings.Repeat(" ", 31), "step ٣.", "３．"} {
		t.Run(text, func(t *testing.T) {
			got := runFlushStream(t, nil, []flushStep{{text: text}, {pause: true}})
			checkEvents(t, got, []string{"text:" + text, "stop"})
		})
	}
}

func TestStreamWebSocket_SameTextSameFlushHoweverSplit(t *testing.T) {
	// The space before the quote must survive the split: the quote opens
	// the next sentence, it does not close "Ready?".
	got := runFlushStream(t, nil, []flushStep{{text: "Ready? "}, {text: "\""}, {pause: true}})
	checkEvents(t, got, []string{"text:Ready? ", "text:\"", "stop"})
}

func TestStreamWebSocket_AutoFlushOff(t *testing.T) {
	off := false
	opts := DefaultWebSocketOptions()
	opts.AutoFlush = &off
	got := runFlushStream(t, opts, []flushStep{{text: "One moment."}, {pause: true}})
	checkEvents(t, got, []string{"text:One moment.", "stop"})
}

func TestAppendTail(t *testing.T) {
	cases := []struct {
		chunks []string
		ended  bool
	}{
		{[]string{"One moment."}, true},
		{[]string{"One moment.", "  \n"}, true},
		{[]string{"The fee is 3." + strings.Repeat(" ", 31)}, false},
		{[]string{"Ready? ", "\""}, false},
		{[]string{"Ready? \""}, false},
		{[]string{"「" + strings.Repeat("猫", 20) + "。」"}, true}, // cut inside a rune: still a whole sentence end
		{[]string{"３．"}, false},
		{[]string{"猫．"}, true},
	}
	for _, c := range cases {
		var tail string
		var ended bool
		for _, chunk := range c.chunks {
			tail, ended = appendTail(tail, chunk)
		}
		if ended != c.ended {
			t.Errorf("%q: ended = %v, want %v", c.chunks, ended, c.ended)
		}
		if !utf8.ValidString(tail) || len(strings.TrimRight(tail, " ")) > autoFlushTailSize {
			t.Errorf("%q: tail %q is not a valid tail", c.chunks, tail)
		}
	}
}

func TestStreamWebSocket_NoAutoFlushWhenTextWasWaiting(t *testing.T) {
	// With no delay the timer is ready as soon as it is armed, together with
	// the text already waiting: the text wins, there was no pause.
	saved := autoFlushDelay
	autoFlushDelay = 0
	defer func() { autoFlushDelay = saved }()
	for i := 0; i < 20; i++ {
		got := runFlushStream(t, nil, []flushStep{{text: "One moment."}, {text: "Here it is"}})
		checkEvents(t, got, []string{"text:One moment.", "text:Here it is", "stop"})
		// The end of the text was waiting: stop, no flush first.
		got = runFlushStream(t, nil, []flushStep{{text: "One moment."}})
		checkEvents(t, got, []string{"text:One moment.", "stop"})
	}
}
