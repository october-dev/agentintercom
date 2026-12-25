package bus

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestActiveAdmissionQueriesAvoidHistoricalIndexes(t *testing.T) {
	a := setupAgents(t, ":memory:")
	defer a.runtime.Close()
	s := sqliteStore(t, a.runtime)
	for _, query := range []string{
		"SELECT COUNT(*) FROM messages WHERE scope_id='test' AND state NOT IN ('acknowledged','expired')",
		"SELECT COUNT(*) FROM tasks WHERE scope_id='test' AND status!='done'",
	} {
		rows, err := s.db.Query("EXPLAIN QUERY PLAN " + query)
		requireNoError(t, err)
		plan := ""
		for rows.Next() {
			var id, parent, unused int
			var detail string
			requireNoError(t, rows.Scan(&id, &parent, &unused, &detail))
			plan += detail
		}
		rows.Close()
		t.Log(plan)
		if !strings.Contains(plan, "_active") {
			t.Errorf("active admission scans historical index: %s", plan)
		}
	}
}

// Inbox checks must read only the agent's waiting messages, already in delivery
// order: neither the scope's whole history nor a sort of the entire backlog.
func TestInboxQueriesReadOnlyWaitingMessagesInOrder(t *testing.T) {
	a := setupAgents(t, ":memory:")
	defer a.runtime.Close()
	s := sqliteStore(t, a.runtime)
	waiting := " FROM messages WHERE scope_id='test' AND to_kind='agent' AND to_id='reviewer' AND state IN ('queued','delivered') AND (expires_at IS NULL OR expires_at>1)"
	for name, query := range map[string]string{
		"ReserveInbox": "SELECT " + messageColumns + waiting + " ORDER BY created_at LIMIT 50",
		"PreviewInbox": "SELECT message_id,from_id,substr(body,1,160)" + waiting + " ORDER BY created_at DESC,message_id DESC LIMIT 100",
		"ClaimWake": `SELECT m.message_id FROM messages m LEFT JOIN wake_attempts w ON w.scope_id=m.scope_id AND w.agent_id=m.to_id AND w.execution_id='e' AND w.message_id=m.message_id
WHERE m.scope_id='test' AND m.to_kind='agent' AND m.to_id='reviewer' AND m.state IN ('queued','delivered') AND (m.expires_at IS NULL OR m.expires_at>1)
AND (w.message_id IS NULL OR (w.outcome='unavailable' AND w.tries<5 AND w.updated_at<1)) ORDER BY m.created_at,m.message_id LIMIT 20`,
	} {
		rows, err := s.db.Query("EXPLAIN QUERY PLAN " + query)
		requireNoError(t, err)
		plan := ""
		for rows.Next() {
			var id, parent, unused int
			var detail string
			requireNoError(t, rows.Scan(&id, &parent, &unused, &detail))
			plan += detail + "; "
		}
		requireNoError(t, rows.Err())
		rows.Close()
		if !strings.Contains(plan, "messages_inbox_pending (scope_id=? AND to_kind=? AND to_id=?)") || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("%s reads more than the waiting messages: %s", name, plan)
		}
	}
}

func TestInboxOrderWithEqualTimestamps(t *testing.T) {
	ctx := context.Background()
	a := setupAgents(t, ":memory:")
	defer a.runtime.Close()
	s := sqliteStore(t, a.runtime)
	now := nowMillis()
	type key struct {
		at int64
		id string
	}
	waiting := []key{}
	for i := range 240 {
		// Insertion order, message ID order and state all disagree, and every
		// timestamp is shared by several messages.
		value := key{now - 1000 + int64(i*7%40), fmt.Sprintf("msg_%03d", i*101%240)}
		state := []string{"queued", "delivered", "delivered", "queued", "acknowledged"}[i%5]
		to := "reviewer"
		if i%11 == 0 {
			to = "planner"
		}
		_, err := s.db.ExecContext(ctx, `INSERT INTO messages(message_id,scope_id,from_kind,from_id,to_kind,to_id,mode,body,context_json,request_hash,state,created_at)
VALUES(?,'test','agent','planner','agent',?,'notify','x','[]','h',?,?)`, value.id, to, state, value.at)
		requireNoError(t, err)
		if to == "reviewer" && state != "acknowledged" {
			waiting = append(waiting, value)
		}
	}
	slices.SortFunc(waiting, func(x, y key) int {
		if x.at != y.at {
			return int(x.at - y.at)
		}
		return strings.Compare(x.id, y.id)
	})
	oldest := []string{}
	for _, value := range waiting {
		oldest = append(oldest, value.id)
	}
	newest := slices.Clone(oldest)
	slices.Reverse(newest)

	notices, err := a.runtime.PreviewInbox(ctx, a.reviewerToken)
	requireNoError(t, err)
	previewed := []string{}
	for _, notice := range notices {
		previewed = append(previewed, notice.ID)
	}
	require(t, slices.Equal(previewed, newest[:100]), "preview order changed: %v", previewed)
	wake, err := a.runtime.ClaimWake(ctx, a.reviewerToken, "claude-socket", 0)
	requireNoError(t, err)
	require(t, slices.Equal(wake.MessageIDs, oldest[:20]), "wake order changed: %v", wake.MessageIDs)
	reservation, err := a.runtime.ReserveInbox(ctx, a.reviewerToken, 50, 0)
	requireNoError(t, err)
	reserved := []string{}
	for _, message := range reservation.Messages {
		reserved = append(reserved, message.ID)
	}
	require(t, slices.Equal(reserved, oldest[:50]), "delivery order changed: %v", reserved)
}

func TestExistingDatabaseGainsPendingInboxIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	first, err := Open(path)
	requireNoError(t, err)
	_, err = sqliteStore(t, first).db.Exec("DROP INDEX messages_inbox_pending")
	requireNoError(t, err)
	requireNoError(t, first.Close())
	second, err := Open(path)
	requireNoError(t, err)
	defer second.Close()
	var count int
	requireNoError(t, sqliteStore(t, second).db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name='messages_inbox_pending'").Scan(&count))
	require(t, count == 1, "reopening an older database did not add the inbox index")
}
