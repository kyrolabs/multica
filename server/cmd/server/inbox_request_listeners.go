package main

import (
	"context"
	"log/slog"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// registerInboxRequestListeners applies the close rules of open inbox
// requests (inbox.IsRequest): a member's reply answers their mention
// request on the nearest question above it, a resolved thread closes the ones raised in it, a
// done or cancelled issue closes its mention requests, and an assignment
// request closes once the issue is done, cancelled or reassigned.
// App requests close in connectedapps when they stop pending.
func registerInboxRequestListeners(bus *events.Bus, queries *db.Queries, pool inbox.TxBeginner) {
	bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		c, ok := payload["comment"].(handler.CommentResponse)
		if !ok || c.AuthorType != "member" {
			return
		}
		// Only a comment the member typed in person answers (InboxAnswersPayloadKey).
		if answers, _ := payload[handler.InboxAnswersPayloadKey].(bool); !answers {
			return
		}
		if err := inbox.Answer(context.Background(), queries, bus,
			parseUUID(e.WorkspaceID), parseUUID(c.IssueID), parseUUID(c.AuthorID), parseUUID(c.ID), c.Content); err != nil {
			slog.Error("inbox: answer requests failed", "comment_id", c.ID, "error", err)
		}
	})

	bus.Subscribe(protocol.EventCommentResolved, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		c, ok := payload["comment"].(handler.CommentResponse)
		if !ok {
			return
		}
		if err := inbox.CloseThread(context.Background(), queries, bus,
			parseUUID(e.WorkspaceID), parseUUID(c.IssueID), parseUUID(c.ID)); err != nil {
			slog.Error("inbox: close resolved thread requests failed", "comment_id", c.ID, "error", err)
		}
	})

	// A deleted comment, or an edit that drops a mention, takes back the
	// mention rows it wrote. A tombstone (deleted with replies) comes as an
	// update with deleted_at set; an edit that still says @all keeps them all.
	bus.Subscribe(protocol.EventCommentUpdated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		c, ok := payload["comment"].(handler.CommentResponse)
		if !ok {
			return
		}
		var keep []pgtype.UUID
		if c.DeletedAt == nil {
			for _, m := range parseMentions(c.Content) {
				if m.Type == "all" {
					return
				}
				if id, err := util.ParseUUID(m.ID); err == nil && m.Type == "member" {
					keep = append(keep, id)
				}
			}
		}
		if err := inbox.ForgetComment(context.Background(), queries, bus,
			parseUUID(e.WorkspaceID), parseUUID(c.IssueID), parseUUID(c.ID), keep); err != nil {
			slog.Error("inbox: forget edited comment mentions failed", "comment_id", c.ID, "error", err)
		}
	})

	bus.Subscribe(protocol.EventCommentDeleted, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		commentID, _ := payload["comment_id"].(string)
		issueID, _ := payload["issue_id"].(string)
		cid, err := util.ParseUUID(commentID)
		if err != nil {
			return
		}
		iid, err := util.ParseUUID(issueID)
		if err != nil {
			return
		}
		if err := inbox.ForgetComment(context.Background(), queries, bus,
			parseUUID(e.WorkspaceID), iid, cid, nil); err != nil {
			slog.Error("inbox: forget deleted comment mentions failed", "comment_id", commentID, "error", err)
		}
	})

	bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		issue, ok := payload["issue"].(handler.IssueResponse)
		if !ok {
			return
		}
		assigneeChanged, _ := payload["assignee_changed"].(bool)
		statusChanged, _ := payload["status_changed"].(bool)
		if !assigneeChanged && !statusChanged {
			return
		}
		ctx := context.Background()
		workspaceID := parseUUID(e.WorkspaceID)
		terminal, err := issuestatus.ExpandCategories(ctx, queries, workspaceID, []string{
			issuestatus.CategoryDone, issuestatus.CategoryClosed,
		})
		if err != nil {
			slog.Error("inbox: resolve terminal statuses failed", "issue_id", issue.ID, "error", err)
			return
		}
		if err := inbox.CloseAssignments(ctx, queries, bus, workspaceID, parseUUID(issue.ID), terminal); err != nil {
			slog.Error("inbox: close assignment requests failed", "issue_id", issue.ID, "error", err)
		}
		if statusChanged {
			if err := inbox.CloseIssue(ctx, pool, queries, bus, workspaceID, parseUUID(issue.ID), terminal); err != nil {
				slog.Error("inbox: close requests of a closed issue failed", "issue_id", issue.ID, "error", err)
			}
		}
	})
}

// paragraphBreak separates a description's paragraphs: a line break, then a
// blank line that may hold spaces or tabs. The answer card splits on the same
// rule (\n\s*\n), and so does migration 759.
var paragraphBreak = regexp.MustCompile(`\n\s*\n`)

// descriptionMentionBody gives each recipient of a description mention what
// it asks them: the description's paragraphs (split by paragraphBreak) that
// name them, else those that mention @all, else the whole description. The
// row shows it as its question, as a comment mention's row shows its comment.
func descriptionMentionBody(description string) func(recipientID string) string {
	paragraphs := paragraphBreak.Split(description, -1)
	pick := func(target string) string {
		var parts []string
		for _, p := range paragraphs {
			if strings.Contains(p, target) {
				parts = append(parts, strings.TrimSpace(p))
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return func(recipientID string) string {
		if body := pick("mention://member/" + recipientID); body != "" {
			return body
		}
		if body := pick("mention://all/"); body != "" {
			return body
		}
		return strings.TrimSpace(description)
	}
}
