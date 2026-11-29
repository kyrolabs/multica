package main

import (
	"context"
	"log/slog"
	"strings"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// registerInboxRequestListeners applies the close rules of open inbox
// requests (inbox.IsRequest): a member's reply answers their mention requests
// in its thread, a resolved thread closes the ones raised in it, and an
// assignment request closes once the issue is done, cancelled or reassigned.
// App requests close in connectedapps when they stop pending.
func registerInboxRequestListeners(bus *events.Bus, queries *db.Queries) {
	bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		c, ok := payload["comment"].(handler.CommentResponse)
		if !ok || c.AuthorType != "member" {
			return
		}
		// The note "Close without answer" leaves answers nothing.
		if note, _ := payload[handler.InboxCloseNotePayloadKey].(bool); note {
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
	})
}

// descriptionMentionText is what a description mention asks: the paragraphs
// of the description that mention one of mentions, so the row shows the
// question, as a comment mention's row shows its comment. Paragraphs are
// separated by a blank line; the whole description when none matches.
func descriptionMentionText(description string, mentions []mention) string {
	var parts []string
	for _, paragraph := range strings.Split(strings.ReplaceAll(description, "\r\n", "\n"), "\n\n") {
		for _, m := range mentions {
			if strings.Contains(paragraph, "mention://"+m.Type+"/"+m.ID) {
				parts = append(parts, strings.TrimSpace(paragraph))
				break
			}
		}
	}
	if len(parts) == 0 {
		return strings.TrimSpace(description)
	}
	return strings.Join(parts, "\n\n")
}
