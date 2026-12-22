package main

import (
	"strings"
	"testing"
)

func TestOperation(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"answer", id}, "call_answer"}, {[]string{"answer", "bad"}, ""},
		{[]string{"work"}, "person_work_list"}, {[]string{"claim", id}, "person_message_claim"},
		{[]string{"finish", id, "delivered"}, "person_message_finish"}, {[]string{"finish", id, "queued"}, ""},
		{[]string{"ring", id, id}, "call_ring"}, {[]string{"approve", id}, "person_inbox_decide"},
		{[]string{"send", id, id, id, id, "notify"}, "person_message_send"},
		{[]string{"reply", id, id, id}, "person_message_send"}, {[]string{"reply", id, id}, ""},
		{[]string{"transcript", id}, "call_transcript_get"}, {[]string{"send", id, id, id, id, "response"}, ""}, {[]string{"join-trusted-link", id}, ""},
	} {
		got, _, err := operation(tc.args, id, strings.NewReader("hello"))
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%v: got %q, %v", tc.args, got, err)
		}
	}
}

func TestReplyUsesOriginalRoute(t *testing.T) {
	const me = "00000000-0000-4000-8000-000000000001"
	const original = "00000000-0000-4000-8000-000000000002"
	_, args, err := operation([]string{"reply", me, me, original}, me, strings.NewReader("done"))
	if err != nil || args["p_reply_to"] != original || args["p_mode"] != "response" || args["p_to_device"] != nil || args["p_to_entry"] != nil {
		t.Fatalf("incorrect reply routing: %v, %v", args, err)
	}
}

func TestPublishIsAnExplicitDeviceRoster(t *testing.T) {
	const device = "00000000-0000-4000-8000-000000000001"
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{"[]", true}, {"null", false}, {"[] {}", false},
		{`[{"entry_id":"00000000-0000-4000-8000-000000000001","kind":"agent","name":"Reviewer","one_liner":"Reads changes"}]`, true},
		{`[{"kind":"workspace","name":"run"}]`, false},
	} {
		path, _, err := operation([]string{"publish", "1"}, device, strings.NewReader(tc.body))
		if (err == nil) != tc.valid || (err == nil && path != "availability_publish") {
			t.Errorf("%s: %s %v", tc.body, path, err)
		}
	}
}
