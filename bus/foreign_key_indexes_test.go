package bus

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Deleting a message makes SQLite look for replies and wake attempts that
// reference it. Without these indexes each lookup reads the whole table.
func TestMessageDeleteUsesForeignKeyIndexes(t *testing.T) {
	a := setupAgents(t, ":memory:")
	defer a.runtime.Close()
	rows, err := sqliteStore(t, a.runtime).db.Query("EXPLAIN QUERY PLAN DELETE FROM messages WHERE scope_id='test' AND message_id IN ('a','b')")
	requireNoError(t, err)
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var detail string
		requireNoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan += detail + "\n"
	}
	requireNoError(t, rows.Err())
	t.Log(plan)
	for _, index := range []string{"messages_replies", "wake_attempts_message"} {
		if !strings.Contains(plan, index+" ") {
			t.Errorf("message delete does not use %s", index)
		}
	}
	for _, scan := range []string{"SCAN messages", "SCAN wake_attempts"} {
		if strings.Contains(plan, scan) {
			t.Errorf("message delete reads a whole table: %s", scan)
		}
	}
}

func TestOpenAddsForeignKeyIndexesOnce(t *testing.T) {
	v9 := filepath.Join(t.TempDir(), "v9.db")
	current := filepath.Join(t.TempDir(), "current.db")
	store, err := OpenStore(current)
	requireNoError(t, err)
	requireNoError(t, store.Close())
	schema, err := os.ReadFile("testdata/schema-v9.sql")
	requireNoError(t, err)
	for path, ddl := range map[string]string{
		v9:      string(schema),
		current: "DROP INDEX IF EXISTS messages_replies; DROP INDEX IF EXISTS wake_attempts_message;",
	} {
		db, err := sql.Open("sqlite", path)
		requireNoError(t, err)
		_, err = db.Exec(ddl)
		requireNoError(t, err)
		requireNoError(t, db.Close())
	}
	for name, path := range map[string]string{"v2": releasedV2Fixture(t), "v9": v9, "current without indexes": current} {
		t.Run(name, func(t *testing.T) {
			// schema_version increases whenever SQLite changes the schema.
			var changes [2]int
			for open := range changes {
				store, err := OpenStore(path)
				requireNoError(t, err)
				defer store.Close()
				var indexes, version int
				requireNoError(t, store.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('messages_replies','wake_attempts_message')").Scan(&indexes))
				requireNoError(t, store.db.QueryRow("PRAGMA user_version").Scan(&version))
				requireNoError(t, store.db.QueryRow("PRAGMA schema_version").Scan(&changes[open]))
				require(t, indexes == 2 && version == schemaVersion, "open %d: %d indexes, schema %d", open+1, indexes, version)
				requireNoError(t, store.Close())
			}
			require(t, changes[0] == changes[1], "second open changed the schema: %v", changes)
		})
	}
}

func TestRetentionRemovesRepliesAndWakeAttemptsWithoutOrphans(t *testing.T) {
	agents := setupAgents(t, ":memory:")
	defer agents.runtime.Close()
	ctx := context.Background()
	db := sqliteStore(t, agents.runtime).db
	old := time.Now().Add(-2 * time.Hour).UnixMilli()
	request := sendTestMessage(t, ctx, agents, SendMessageInput{To: "reviewer", Body: "request", Mode: MessageRequest})
	setMessageState(t, agents, request.MessageID, DeliveryDelivered, 0, old)
	reply, err := agents.runtime.SendMessage(ctx, agents.reviewerToken, SendMessageInput{To: "planner", Body: "reply", Mode: MessageResponse, ResponseTo: request.MessageID})
	requireNoError(t, err)
	for _, id := range []string{request.MessageID, reply.MessageID} {
		setMessageState(t, agents, id, DeliveryAcknowledged, old, old)
	}
	queued := sendTestMessage(t, ctx, agents, SendMessageInput{To: "reviewer", Body: "still queued"})
	_, err = db.Exec(`INSERT INTO wake_attempts SELECT scope_id,to_id,'execution',message_id,'wake_'||message_id,'submitted',1,created_at FROM messages`)
	requireNoError(t, err)

	_, err = db.Exec(`DELETE FROM messages WHERE message_id=?`, request.MessageID)
	require(t, err != nil && isStorageConstraint(err), "deleted a request whose reply remains: %v", err)

	result, err := agents.runtime.PruneScope(ctx, agents.scope.ScopeToken, PruneScopeInput{Before: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano), Execute: true})
	requireNoError(t, err)
	require(t, result.Records.Messages == 2, "unexpected retention result: %#v", result)
	for id, want := range map[string]int{request.MessageID: 0, reply.MessageID: 0, queued.MessageID: 1} {
		requireRowCount(t, agents, "messages", "message_id", id, want)
		requireRowCount(t, agents, "wake_attempts", "message_id", id, want)
	}
	var violations int
	requireNoError(t, db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations))
	require(t, violations == 0, "%d foreign key violations after retention", violations)
}
