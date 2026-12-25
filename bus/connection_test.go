package bus

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// replaceConnection makes the pool discard its only connection, which is what
// happens when a cancelled request interrupts a query. No timing is involved.
func replaceConnection(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	raw := func(result error) (connection any) {
		conn, err := s.db.Conn(ctx)
		requireNoError(t, err)
		defer conn.Close()
		if err := conn.Raw(func(c any) error { connection = c; return result }); err != result {
			t.Fatal(err)
		}
		return connection
	}
	old := raw(driver.ErrBadConn)
	require(t, raw(nil) != old, "the pool kept its connection")
}

func requireConnectionSettings(t *testing.T, s *Store, when string) {
	t.Helper()
	for pragma, want := range map[string]string{
		"foreign_keys": "1", "busy_timeout": "2500", "synchronous": "2", "journal_mode": "wal",
	} {
		var got string
		requireNoError(t, s.db.QueryRow("PRAGMA "+pragma).Scan(&got))
		if got != want {
			t.Errorf("%s: %s is %s, want %s", when, pragma, got, want)
		}
	}
}

func TestReplacedConnectionKeepsSettings(t *testing.T) {
	for _, fixture := range []string{"", "schema-v2-rc4.sql", "schema-v9.sql"} {
		t.Run("from "+fixture, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bus #1 50%25.db")
			if fixture != "" {
				ddl, err := os.ReadFile("testdata/" + fixture)
				requireNoError(t, err)
				db, err := sql.Open("sqlite", path)
				requireNoError(t, err)
				_, err = db.Exec(string(ddl))
				requireNoError(t, err)
				requireNoError(t, db.Close())
			}
			s, err := OpenStore(path)
			requireNoError(t, err)
			defer s.Close()
			requireConnectionSettings(t, s, "after opening")
			replaceConnection(t, s)
			requireConnectionSettings(t, s, "after replacement")
		})
	}
}

func TestDeletesCascadeOnReplacedConnection(t *testing.T) {
	agents := setupAgents(t, filepath.Join(t.TempDir(), "bus.db"))
	defer agents.runtime.Close()
	ctx := context.Background()
	s := sqliteStore(t, agents.runtime)
	requireCounts := func(when string, want int) {
		t.Helper()
		for _, table := range []string{"messages", "wake_attempts"} {
			var count int
			requireNoError(t, s.db.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&count))
			if count != want {
				t.Errorf("%s: %d rows in %s, want %d", when, count, table, want)
			}
		}
	}
	finished := sendTestMessage(t, ctx, agents, SendMessageInput{To: "reviewer", Body: "finished"})
	sendTestMessage(t, ctx, agents, SendMessageInput{To: "reviewer", Body: "waiting"})
	batch, err := agents.runtime.ClaimWake(ctx, agents.reviewerToken, "claude-socket", 0)
	requireNoError(t, err)
	requireNoError(t, agents.runtime.FinishWake(ctx, agents.reviewerToken, batch.AttemptID, "submitted"))
	setMessageState(t, agents, finished.MessageID, DeliveryAcknowledged, nowMillis()-1000, nowMillis()-1000)
	requireCounts("before prune", 2)

	replaceConnection(t, s)
	_, err = agents.runtime.PruneScope(ctx, agents.scope.ScopeToken, PruneScopeInput{Before: time.Now().UTC().Format(time.RFC3339Nano), Execute: true})
	requireNoError(t, err)
	requireCounts("after prune", 1)

	replaceConnection(t, s)
	deleted, err := agents.runtime.DeleteScope(ctx, agents.scope.ScopeID)
	require(t, err == nil && deleted, "delete scope: %v %v", deleted, err)
	requireCounts("after delete", 0)
}
