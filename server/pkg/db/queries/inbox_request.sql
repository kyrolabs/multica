-- Open requests: inbox rows that wait for their recipient (inbox.IsRequest).
-- Each close rule below only moves a row out of 'open', so running one twice,
-- or two at once, settles on the first answer. An open request is never
-- archived, so every lookup keeps archived = false and stays on the partial
-- index idx_inbox_active_by_issue.

-- name: AnswerInboxRequests :many
-- A comment the recipient typed on the issue answers the one question it
-- replies to: the nearest comment above it that asks them something
-- (reply_request_comment_id), if that request is still open. Their other open
-- requests on the issue stay open, and a comment that replies to no question
-- answers none. The request of a structured decision is answered with its
-- decision, in the comment's own transaction (answerDecisionsForComment).
UPDATE inbox_item i SET request_state = 'answered',
       request_answer = sqlc.arg('answer')::text,
       request_closed_at = now()
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.recipient_type = 'member' AND i.recipient_id = sqlc.arg('recipient_id')
  AND i.issue_id = sqlc.arg('issue_id')
  AND i.archived = false
  AND i.type = 'mentioned' AND i.request_state = 'open'
  AND NULLIF(i.details->>'comment_id', '')::uuid = reply_request_comment_id(sqlc.arg('comment_id')::uuid, sqlc.arg('recipient_id'))
  AND NOT EXISTS (SELECT 1 FROM issue_decision d
                  WHERE d.workspace_id = i.workspace_id
                    AND d.recipient_id = i.recipient_id
                    AND d.comment_id = NULLIF(i.details->>'comment_id', '')::uuid)
RETURNING i.id, i.recipient_id;

-- name: AnswerInboxRequest :one
-- The reply posted from one open mention request's card answers that request.
UPDATE inbox_item SET request_state = 'answered',
       request_answer = sqlc.arg('answer')::text,
       request_closed_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND recipient_type = 'member' AND recipient_id = sqlc.arg('recipient_id')
  AND type = 'mentioned' AND request_state = 'open'
RETURNING *;

-- name: CloseInboxThreadRequests :many
-- A resolved thread closes every open mention request raised in it, except
-- the request of a structured decision asked of that recipient: it closes
-- with its decision, in the resolve's own transaction, and only when the
-- recipient in person resolved the thread (declineResolvedDecisions).
UPDATE inbox_item i SET request_state = 'closed', request_closed_at = now()
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.issue_id = sqlc.arg('issue_id')
  AND i.archived = false
  AND i.type = 'mentioned' AND i.request_state = 'open'
  AND NULLIF(i.details->>'comment_id', '') IS NOT NULL
  AND comment_thread_root_id(NULLIF(i.details->>'comment_id', '')::uuid)
      = comment_thread_root_id(sqlc.arg('comment_id')::uuid)
  AND NOT EXISTS (SELECT 1 FROM issue_decision d
                  WHERE d.workspace_id = i.workspace_id
                    AND d.recipient_id = i.recipient_id
                    AND d.comment_id = NULLIF(i.details->>'comment_id', '')::uuid)
RETURNING i.id, i.recipient_id;

-- name: CloseInboxAssignmentRequests :many
-- An assignment request ends when the issue is no longer the recipient's to
-- do: it reached a terminal status, or someone else holds it.
UPDATE inbox_item i SET request_state = 'closed', request_closed_at = now()
FROM issue iss
WHERE iss.id = i.issue_id
  AND i.workspace_id = sqlc.arg('workspace_id')
  AND i.issue_id = sqlc.arg('issue_id')
  AND i.archived = false
  AND i.type = 'issue_assigned' AND i.request_state = 'open'
  AND (iss.status = ANY(sqlc.arg('terminal_status_keys')::text[])
       OR iss.assignee_type IS DISTINCT FROM 'member'
       OR iss.assignee_id IS DISTINCT FROM i.recipient_id)
RETURNING i.id, i.recipient_id;

-- name: CloseInboxIssueRequests :many
-- An issue that reached a terminal status leaves nothing to answer on it: its
-- open mention requests close, structured decisions included (their decision
-- is withdrawn by WithdrawIssueDecisionsOnClosedIssue).
UPDATE inbox_item i SET request_state = 'closed', request_closed_at = now()
FROM issue iss
WHERE iss.id = i.issue_id
  AND i.workspace_id = sqlc.arg('workspace_id')
  AND i.issue_id = sqlc.arg('issue_id')
  AND i.archived = false
  AND i.type = 'mentioned' AND i.request_state = 'open'
  AND iss.status = ANY(sqlc.arg('terminal_status_keys')::text[])
RETURNING i.id, i.recipient_id;

-- name: AnswerOpenInboxRequestsOnIssue :many
-- The recipient answered outside Multica every open question on one issue
-- (multica inbox answer --issue): their open mention requests there, snoozed
-- ones included. Assignment and app requests close by their own rules.
UPDATE inbox_item SET request_state = 'answered',
       request_answer = sqlc.arg('answer')::text,
       request_closed_at = now()
WHERE workspace_id = sqlc.arg('workspace_id') AND issue_id = sqlc.arg('issue_id')
  AND recipient_type = 'member' AND recipient_id = sqlc.arg('recipient_id')
  AND archived = false AND type = 'mentioned' AND request_state = 'open'
RETURNING id;

-- name: AnswerInboxRequestElsewhere :one
-- The recipient answered one open mention request outside Multica (in a
-- chat, by mail); answer records where or what, as a quote or a link.
UPDATE inbox_item SET request_state = 'answered',
       request_answer = sqlc.arg('answer')::text,
       request_closed_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND recipient_type = 'member' AND recipient_id = sqlc.arg('recipient_id')
  AND type = 'mentioned' AND request_state = 'open'
RETURNING *;

-- name: CloseAppRequestInbox :many
-- A decided, withdrawn or expired app request leaves nothing to answer.
UPDATE inbox_item SET request_state = 'closed', request_closed_at = now()
WHERE workspace_id = sqlc.arg('workspace_id')
  AND type IN ('app_action_requested', 'app_connect_requested')
  AND request_state = 'open'
  AND details->>'request_id' = sqlc.arg('request_id')::text
RETURNING id, recipient_id;

-- name: CloseInboxRequest :one
-- "Close without answer" on one of the caller's open requests.
UPDATE inbox_item SET request_state = 'closed', request_closed_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND recipient_type = 'member' AND recipient_id = sqlc.arg('recipient_id')
  AND request_state = 'open'
RETURNING *;

-- name: CountOpenInboxRequests :one
-- The open requests a bulk archive left in place, counted as the list shows
-- them: one per issue (KYRO-359), snoozed ones are out of the inbox until they
-- come back, and rows in projects the caller cannot see (hidden_project_ids)
-- are not counted.
SELECT count(DISTINCT COALESCE(i.issue_id, i.id)) FROM inbox_item i
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.recipient_type = 'member' AND i.recipient_id = sqlc.arg('recipient_id')
  AND i.archived = false AND i.request_state = 'open'
  AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(
      (SELECT hidden_issue.project_id FROM issue hidden_issue WHERE hidden_issue.id = i.issue_id),
      '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])));

-- name: ListOpenInboxRequestsPage :many
-- One page of the caller's open requests, newest first, after the cursor
-- (the previous page's last created_at and id). Same columns as
-- ListInboxItems, whose row type the handler converts this one to. Requests
-- are never trimmed, so the list pages through them instead of capping them.
SELECT i.*,
       iss.number AS issue_number,
       iss.status AS issue_status,
       iss.priority AS issue_priority,
       iss.project_id AS issue_project_id,
       iss.assignee_type AS issue_assignee_type,
       iss.assignee_id AS issue_assignee_id,
       iss.due_date AS issue_due_date,
       ARRAY(SELECT il.label_id::text FROM issue_to_label il
             WHERE iss.id IS NOT NULL AND il.issue_id = iss.id
             ORDER BY il.label_id)::text[] AS issue_label_ids
FROM inbox_item i
LEFT JOIN issue iss ON iss.id = i.issue_id
WHERE i.workspace_id = sqlc.arg('workspace_id') AND i.recipient_type = 'member' AND i.recipient_id = sqlc.arg('recipient_id')
  AND i.archived = false AND i.request_state = 'open'
  AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(iss.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
  AND (sqlc.narg('before_created_at')::timestamptz IS NULL
       OR (i.created_at, i.id) < (sqlc.narg('before_created_at')::timestamptz, sqlc.narg('before_id')::uuid))
ORDER BY i.created_at DESC, i.id DESC
LIMIT sqlc.arg('page_size');

-- name: DeleteInboxMentionsForComment :many
-- A deleted comment, or an edit that dropped a member's mention, takes back
-- the mention rows it wrote (KYRO-369): the question no longer exists, so it
-- leaves Needs you and the inbox. keep_recipient_ids are the members the
-- comment still mentions. The row of a structured decision follows its
-- decision instead (withdrawDeletedDecisions).
DELETE FROM inbox_item i
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.issue_id = sqlc.arg('issue_id')
  AND i.type = 'mentioned'
  AND i.details->>'comment_id' = sqlc.arg('comment_id')::text
  AND NOT (i.recipient_id = ANY(sqlc.arg('keep_recipient_ids')::uuid[]))
  AND NOT EXISTS (SELECT 1 FROM issue_decision d
                  WHERE d.workspace_id = i.workspace_id
                    AND d.recipient_id = i.recipient_id
                    AND d.comment_id::text = i.details->>'comment_id')
RETURNING i.id, i.recipient_id;
