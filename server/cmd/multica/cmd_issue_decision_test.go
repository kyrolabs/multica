package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/spf13/cobra"
)

func TestIssueDecisionAskSendsOneQuestionToTheMember(t *testing.T) {
	var key string
	requests := fakeInboxServer(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /api/issues/" + inboxIssue1:   reply(`{"id":"` + inboxIssue1 + `","identifier":"MUL-1"}`),
		"GET /api/workspaces/ws-1/members": reply(`[{"user_id":"` + inboxMember + `","name":"Jiayuan"}]`),
		"POST /api/issues/" + inboxIssue1 + "/decisions": func(w http.ResponseWriter, r *http.Request) {
			key = r.Header.Get("Idempotency-Key")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"d1","state":"open","question":"Ship?","options":["Yes","No"],"pick":1}`))
		},
	})
	run := func(flags map[string]string, options ...string) error {
		register := func(c *cobra.Command) {
			c.Flags().String("to", "", "")
			c.Flags().String("question", "", "")
			c.Flags().StringArray("option", nil, "")
			c.Flags().Int("pick", 0, "")
			c.Flags().String("parent", "", "")
			c.Flags().String("output", "json", "")
			c.Flags().Bool("full-id", false, "")
			for _, o := range options {
				_ = c.Flags().Set("option", o)
			}
		}
		_, err := runInboxCommand(t, register, runIssueDecisionAsk, []string{inboxIssue1}, flags)
		return err
	}
	if err := run(map[string]string{"to": "Jiayuan", "question": "Ship?", "pick": "1"}, "Yes", "No"); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	last := (*requests)[len(*requests)-1]
	if err := json.Unmarshal([]byte(last.body), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["recipient_id"] != inboxMember || sent["question"] != "Ship?" || sent["pick"] != float64(1) || len(sent["options"].([]any)) != 2 || key == "" {
		t.Fatalf("sent %v with key %q", sent, key)
	}

	// A third option is refused before any request.
	before := len(*requests)
	if err := run(map[string]string{"to": "Jiayuan", "question": "Ship?"}, "Yes", "No", "Later"); err == nil || len(*requests) != before {
		t.Fatalf("a third option: err=%v, requests sent=%d", err, len(*requests)-before)
	}
}
