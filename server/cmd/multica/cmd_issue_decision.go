package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// multica issue decision {ask|list|withdraw} — structured decisions (KYRO-86).
// A decision is one question to one member, with up to 2 options and the
// asker's pick. The member answers from their inbox; the answer is a reply in
// the question's thread, which wakes the asking agent.

var issueDecisionCmd = &cobra.Command{
	Use:   "decision",
	Short: "Ask a member a decision on an issue, list decisions, withdraw one",
}

var issueDecisionAskCmd = &cobra.Command{
	Use:   "ask <issue-id>",
	Short: "Ask a member one question, with up to 2 options",
	Long: `Ask a member one question on an issue. The question is posted as a comment
that mentions them, and waits in their inbox until they pick an option, reply
in its thread, or close it. Run "multica issue decision list" first so the
same question is not asked twice.`,
	Example: `  multica issue decision ask KYRO-57 --to "Stéphane" \
    --question "Send campaign 1 today?" --option "Send today" --option "Wait for Monday" --pick 1`,
	Args: exactArgs(1),
	RunE: runIssueDecisionAsk,
}

var issueDecisionListCmd = &cobra.Command{
	Use:   "list <issue-id>",
	Short: "List the decisions on an issue (open ones by default)",
	Args:  exactArgs(1),
	RunE:  runIssueDecisionList,
}

var issueDecisionWithdrawCmd = &cobra.Command{
	Use:   "withdraw <issue-id> <decision-id>",
	Short: "Withdraw an open decision you asked",
	Args:  exactArgs(2),
	RunE:  runIssueDecisionWithdraw,
}

func init() {
	issueDecisionCmd.AddCommand(issueDecisionAskCmd, issueDecisionListCmd, issueDecisionWithdrawCmd)

	issueDecisionAskCmd.Flags().String("to", "", "Member to ask (name or ID)")
	issueDecisionAskCmd.Flags().String("question", "", "The question, one line")
	issueDecisionAskCmd.Flags().StringArray("option", nil, "An option, plain text with no links or mentions (repeat for the second; at most 2)")
	issueDecisionAskCmd.Flags().Int("pick", 0, "Your pick: the number of an option (1 or 2)")
	issueDecisionAskCmd.Flags().String("parent", "", "Post the question as a reply to this comment (required inside a comment-triggered run)")
	issueDecisionListCmd.Flags().String("state", "open", "open, answered, declined, withdrawn, or all")
	for _, c := range []*cobra.Command{issueDecisionAskCmd, issueDecisionListCmd, issueDecisionWithdrawCmd} {
		c.Flags().String("output", "table", "Output format: table or json")
		c.Flags().Bool("full-id", false, "Show full UUIDs in table output")
	}

	issueCmd.AddCommand(issueDecisionCmd)
}

func runIssueDecisionAsk(cmd *cobra.Command, args []string) error {
	to, _ := cmd.Flags().GetString("to")
	question, _ := cmd.Flags().GetString("question")
	options, _ := cmd.Flags().GetStringArray("option")
	pick, _ := cmd.Flags().GetInt("pick")
	parent, _ := cmd.Flags().GetString("parent")
	if strings.TrimSpace(to) == "" || strings.TrimSpace(question) == "" {
		return fmt.Errorf("--to and --question are required")
	}
	if len(options) > 2 {
		return fmt.Errorf("at most 2 --option values")
	}
	if pick != 0 && (pick < 1 || pick > len(options)) {
		return fmt.Errorf("--pick must be the number of one of the options (1 to %d)", len(options))
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	_, recipientID, err := resolveAssignee(ctx, client, to, assigneeKinds{member: true})
	if err != nil {
		return fmt.Errorf("resolve --to: %w", err)
	}

	body := map[string]any{"recipient_id": recipientID, "question": question, "options": options}
	if pick != 0 {
		body["pick"] = pick
	}
	if parent != "" {
		body["parent_id"] = parent
	}
	var decision map[string]any
	// One key per invocation, so a retry of this request asks once.
	headers := map[string]string{"Idempotency-Key": "decision-ask-" + uuid.NewString()}
	if _, err := client.PostJSONWithHeaders(ctx, "/api/issues/"+issueRef.ID+"/decisions", body, headers, &decision); err != nil {
		return fmt.Errorf("ask decision: %w", err)
	}
	return printDecisions(cmd, []any{decision}, true)
}

func runIssueDecisionList(cmd *cobra.Command, args []string) error {
	state, _ := cmd.Flags().GetString("state")
	if state == "all" {
		state = ""
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	var result map[string]any
	if err := client.GetJSON(ctx, "/api/issues/"+issueRef.ID+"/decisions?"+url.Values{"state": {state}}.Encode(), &result); err != nil {
		return fmt.Errorf("list decisions: %w", err)
	}
	decisions, _ := result["decisions"].([]any)
	if decisions == nil {
		decisions = []any{}
	}
	return printDecisions(cmd, decisions, false)
}

func runIssueDecisionWithdraw(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	decisionID := strings.TrimSpace(args[1])
	if !uuidRegexp.MatchString(decisionID) {
		// A short ID from the table: match it against the open decisions.
		var result struct {
			Decisions []struct {
				ID string `json:"id"`
			} `json:"decisions"`
		}
		if err := client.GetJSON(ctx, "/api/issues/"+issueRef.ID+"/decisions?state=open", &result); err != nil {
			return fmt.Errorf("list decisions: %w", err)
		}
		var matches []string
		for _, d := range result.Decisions {
			if strings.HasPrefix(d.ID, decisionID) {
				matches = append(matches, d.ID)
			}
		}
		if len(matches) != 1 {
			return fmt.Errorf("%q matches %d open decisions on this issue; use the full ID", decisionID, len(matches))
		}
		decisionID = matches[0]
	}
	var decision map[string]any
	if err := client.PostJSON(ctx, "/api/issues/"+issueRef.ID+"/decisions/"+decisionID+"/withdraw", map[string]any{}, &decision); err != nil {
		return fmt.Errorf("withdraw decision: %w", err)
	}
	return printDecisions(cmd, []any{decision}, true)
}

func printDecisions(cmd *cobra.Command, decisions []any, single bool) error {
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		if single && len(decisions) == 1 {
			return cli.PrintJSON(os.Stdout, decisions[0])
		}
		return cli.PrintJSON(os.Stdout, decisions)
	}
	fullID, _ := cmd.Flags().GetBool("full-id")
	rows := make([][]string, 0, len(decisions))
	for _, raw := range decisions {
		d, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var opts []string
		list, _ := d["options"].([]any)
		pick, _ := d["pick"].(float64)
		answer, _ := d["answer_option"].(float64)
		for i, o := range list {
			label := strconv.Itoa(i+1) + ". " + fmt.Sprint(o)
			if int(pick) == i+1 {
				label += " (pick)"
			}
			if int(answer) == i+1 {
				label += " (answer)"
			}
			opts = append(opts, label)
		}
		rows = append(rows, []string{
			displayID(strVal(d, "id"), fullID), strVal(d, "state"), strVal(d, "question"), strings.Join(opts, "; "), strVal(d, "answer"),
		})
	}
	cli.PrintTable(os.Stdout, []string{"ID", "STATE", "QUESTION", "OPTIONS", "ANSWER"}, rows)
	return nil
}
