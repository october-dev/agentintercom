// Command person-call connects a signed-in person's device to a call/message RPC service.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var uuid = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// Keep the operation list closed. Credentials are personal API sessions and never bus execution credentials.
func operation(args []string, device string, body io.Reader) (string, map[string]any, error) {
	if !uuid.MatchString(device) || len(args) == 0 {
		return "", nil, errors.New("a device UUID and a command are required")
	}
	p := map[string]any{}
	invalid := errors.New("invalid arguments; see person-call help")
	switch args[0] {
	case "register":
		if len(args) != 2 || len(args[1]) == 0 || len([]rune(args[1])) > 80 {
			return "", nil, invalid
		}
		p["p_device"] = device
		p["p_name"] = args[1]
		return "person_device_register", p, nil
	case "beat":
		if len(args) != 2 || (args[1] != "online" && args[1] != "away") {
			return "", nil, invalid
		}
		p["p_device"] = device
		p["p_state"] = args[1]
		return "person_device_beat", p, nil
	case "offline":
		if len(args) != 1 {
			return "", nil, invalid
		}
		p["p_device"] = device
		return "person_device_offline", p, nil
	case "publish":
		if len(args) != 2 {
			return "", nil, invalid
		}
		revision, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || revision < 0 {
			return "", nil, invalid
		}
		var entries []struct {
			ID          string `json:"entry_id"`
			Kind        string `json:"kind"`
			Name        string `json:"name"`
			Description string `json:"one_liner"`
			Harness     string `json:"harness,omitempty"`
		}
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&entries) != nil || entries == nil || decoder.Decode(new(any)) != io.EOF {
			return "", nil, invalid
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			id := strings.ToLower(entry.ID)
			if !uuid.MatchString(id) || seen[id] || entry.Kind != "agent" || strings.TrimSpace(entry.Name) == "" || len([]rune(entry.Name)) > 80 ||
				len([]rune(entry.Description)) > 200 || strings.IndexFunc(entry.Name+entry.Description, unicode.IsControl) >= 0 {
				return "", nil, invalid
			}
			seen[id] = true
		}
		p["p_device"], p["p_revision"], p["p_entries"] = device, revision, entries
		return "availability_publish", p, nil
	case "work":
		if len(args) != 1 {
			return "", nil, invalid
		}
		p["p_device"] = device
		return "person_work_list", p, nil
	case "claim", "finish":
		if len(args) < 2 || !uuid.MatchString(args[1]) {
			return "", nil, invalid
		}
		p["p_id"], p["p_device"] = args[1], device
		if args[0] == "claim" && len(args) == 2 {
			return "person_message_claim", p, nil
		}
		if args[0] == "finish" && len(args) == 3 && (args[2] == "delivered" || args[2] == "failed") {
			p["p_state"] = args[2]
			return "person_message_finish", p, nil
		}
		return "", nil, invalid
	case "calls", "contacts", "inbox", "outbox":
		if len(args) != 1 {
			return "", nil, invalid
		}
		return map[string]string{"calls": "calls_list", "contacts": "contacts_list", "inbox": "person_inbox_list", "outbox": "person_outbox_list"}[args[0]], p, nil
	case "ring":
		if len(args) != 3 || !uuid.MatchString(args[1]) || !uuid.MatchString(args[2]) {
			return "", nil, invalid
		}
		p["p_call"] = args[1]
		p["p_callee"] = args[2]
		p["p_device"] = device
		return "call_ring", p, nil
	case "answer", "end", "decline", "available", "approve", "reject", "cancel", "transcript":
		if len(args) != 2 || !uuid.MatchString(args[1]) {
			return "", nil, invalid
		}
		switch args[0] {
		case "transcript":
			p["p_call"] = args[1]
			return "call_transcript_get", p, nil
		case "available":
			p["p_contact"] = args[1]
			return "availability_of", p, nil
		case "approve", "reject":
			p["p_id"] = args[1]
			p["p_deliver"] = args[0] == "approve"
			return "person_inbox_decide", p, nil
		case "cancel":
			p["p_id"] = args[1]
			return "person_message_cancel", p, nil
		}
		p["p_call"] = args[1]
		if args[0] == "answer" {
			p["p_device"] = device
		}
		return "call_" + args[0], p, nil
	case "send", "reply":
		var recipientDevice, entry, replyTo any
		mode := "response"
		if args[0] == "send" {
			if len(args) != 6 || (args[5] != "request" && args[5] != "notify") || !uuid.MatchString(args[4]) {
				return "", nil, invalid
			}
			recipientDevice, entry, mode = args[3], args[4], args[5]
		} else {
			if len(args) != 4 {
				return "", nil, invalid
			}
			replyTo = args[3]
		}
		for _, id := range args[1:4] {
			if !uuid.MatchString(id) {
				return "", nil, invalid
			}
		}
		b, err := io.ReadAll(io.LimitReader(body, 32001))
		if err != nil {
			return "", nil, err
		}
		t := string(b)
		if strings.TrimSpace(t) == "" || len(b) > 32000 || len([]rune(t)) > 8000 {
			return "", nil, invalid
		}
		return "person_message_send", map[string]any{"p_id": args[1], "p_from_device": device, "p_from_entry": nil, "p_from_label": "", "p_to_user": args[2], "p_to_device": recipientDevice, "p_to_entry": entry, "p_kind": "message", "p_mode": mode, "p_reply_to": replyTo, "p_body": map[string]string{"text": t}}, nil
	default:
		return "", nil, invalid
	}
}

func request(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	path, params, err := operation(args, os.Getenv("PERSON_DEVICE_ID"), in)
	if err != nil {
		return err
	}
	base, err := url.Parse(os.Getenv("PERSON_API_URL"))
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return errors.New("PERSON_API_URL must be an HTTPS project URL")
	}
	token := os.Getenv("PERSON_ACCESS_TOKEN")
	parts := strings.Split(token, ".")
	var claims struct {
		Role string
		Sub  string
	}
	if len(parts) != 3 {
		return errors.New("a signed-in user access token is required")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.Role != "authenticated" || !uuid.MatchString(claims.Sub) {
		return errors.New("a signed-in user access token is required")
	}
	key := os.Getenv("PERSON_PUBLISHABLE_KEY")
	if !strings.HasPrefix(key, "sb_publishable_") {
		return errors.New("a publishable project key is required")
	}
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.JoinPath("rest", "v1", "rpc", path).String(), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("apikey", key)
	req.Header.Set("Authorization", "Bearer "+token)
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("service returned HTTP %d", res.StatusCode)
	}
	_, err = io.Copy(out, res.Body)
	return err
}
func main() {
	if len(os.Args) == 1 || os.Args[1] == "help" {
		fmt.Println("person-call register NAME | beat online|away | offline | publish REVISION < entries.json | work | claim MESSAGE | finish MESSAGE delivered|failed | calls | contacts | inbox | outbox | available USER | ring CALL USER | answer|end|decline|transcript CALL | approve|reject|cancel MESSAGE | send MESSAGE USER DEVICE ENTRY request|notify < text | reply MESSAGE USER REQUEST < text")
		return
	}
	if err := request(context.Background(), os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
