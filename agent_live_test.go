package fishaudio

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestAgents_DataRetentionAndWebPageSourceLive reads and sets an agent's data
// retention and imports and refreshes a web page source, against the real API.
// It runs only when FISH_LIVE_TESTS=1 and FISH_API_KEY are set, deletes what it
// made, also after a failure, and is not billed.
func TestAgents_DataRetentionAndWebPageSourceLive(t *testing.T) {
	key := os.Getenv("FISH_API_KEY")
	if os.Getenv("FISH_LIVE_TESTS") != "1" || key == "" {
		t.Skip("set FISH_LIVE_TESTS=1 and FISH_API_KEY to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	agents := NewClient(WithAPIKey(key)).Agents

	t.Run("data retention", func(t *testing.T) {
		agent, err := agents.Create(ctx, &AgentCreatePayload{Name: "sdk live test: data retention"})
		if err != nil {
			t.Fatal(err)
		}
		defer cleanUp(t, "agent", func(ctx context.Context) error { return agents.Delete(ctx, agent.AgentID) })

		retention, err := agents.DataRetention.Get(ctx, agent.AgentID)
		if err != nil || retention.AgentID != agent.AgentID || !retention.Hours.IsNull() {
			t.Fatalf("Get() = %+v, %v", retention, err)
		}
		lowest := retention.Policy.MinHours
		// A new agent has no sessions, so nothing is shortened.
		updated, err := agents.DataRetention.Update(ctx, agent.AgentID, &AgentDataRetentionUpdatePayload{Hours: Value(lowest)})
		if err != nil {
			t.Fatalf("Update(%d): %v", lowest, err)
		}
		if h, ok := updated.Hours.Get(); !ok || h != lowest {
			t.Fatalf("Update(%d) = %+v", lowest, updated)
		}
		if n, _ := updated.RescheduledSessions.Get(); n != 0 {
			t.Errorf("rescheduled_sessions = %d", n)
		}
		_, err = agents.DataRetention.Update(ctx, agent.AgentID, &AgentDataRetentionUpdatePayload{Hours: Value(retention.Policy.MaxHours + 1)})
		var invalid *ValidationError
		if !errors.As(err, &invalid) {
			t.Errorf("over the policy: %T %v, want *ValidationError", err, err)
		}
		reset, err := agents.DataRetention.Update(ctx, agent.AgentID, &AgentDataRetentionUpdatePayload{Hours: Null[int]()})
		if err != nil || !reset.Hours.IsNull() {
			t.Errorf("reset = %+v, %v", reset, err)
		}
	})

	t.Run("web page source", func(t *testing.T) {
		sources := agents.Knowledge.Sources
		var invalid *ValidationError
		bare, err := sources.Create(ctx, &KnowledgeSourcesCreateParams{Name: Value("no file, no url")})
		if err == nil && bare != nil {
			cleanUp(t, "source made without a file or a URL", func(ctx context.Context) error { return sources.Delete(ctx, bare.KnowledgeSourceID) })
			t.Fatalf("neither a file nor a URL: created %+v, want *ValidationError", bare)
		}
		if !errors.As(err, &invalid) {
			t.Errorf("neither a file nor a URL: %T %v, want *ValidationError", err, err)
		}
		source, err := sources.Create(ctx, &KnowledgeSourcesCreateParams{URL: Value("https://example.com")})
		if err != nil {
			t.Fatal(err)
		}
		defer cleanUp(t, "web page source", func(ctx context.Context) error { return sources.Delete(ctx, source.KnowledgeSourceID) })
		if u, _ := source.SourceURL.Get(); u != "https://example.com" {
			t.Errorf("source_url = %+v", source.SourceURL)
		}
		refreshed, err := sources.Refresh(ctx, source.KnowledgeSourceID)
		if err != nil {
			t.Fatalf("Refresh(): %v", err)
		}
		if at, ok := refreshed.LastFetchedAt.Get(); !ok || at == "" || refreshed.LastFetchedAt == source.LastFetchedAt {
			t.Errorf("Refresh() = %+v", refreshed)
		}

		file, err := sources.Create(ctx, &KnowledgeSourcesCreateParams{Source: File{Name: "hours.md", Content: strings.NewReader("Open 9-5")}})
		if err != nil {
			t.Fatal(err)
		}
		defer cleanUp(t, "file source", func(ctx context.Context) error { return sources.Delete(ctx, file.KnowledgeSourceID) })
		_, err = sources.Refresh(ctx, file.KnowledgeSourceID)
		var bad *BadRequestError
		if !errors.As(err, &bad) {
			t.Errorf("refresh of a file source: %T %v, want *BadRequestError", err, err)
		}
	})
}

// cleanUp deletes what a live test made with a context of its own, so a slow
// test still cleans up, and fails the test when the delete fails.
func cleanUp(t *testing.T, what string, del func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := del(ctx); err != nil {
		t.Errorf("delete the %s: %v", what, err)
	}
}
