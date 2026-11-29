-- Rows written before request_state existed get it from their source as it
-- stands now, so a request already waiting at upgrade is protected like a new
-- one. A waiting request the old server archived (archive did not spare it)
-- comes back to the inbox. Only member rows not set yet are touched, so
-- running this again changes nothing.
--
-- Still waiting means: an app request that is pending; an assignment the
-- recipient still holds on an issue that is not done or closed; a mention of
-- the recipient by name, on an issue that is not done or closed, with no
-- reply from them in its thread and no resolution. A mention in the issue
-- description has no thread, so it waits until answered from its card. Old
-- mentions on done or closed issues are left as they are.
WITH open_issue AS (
    SELECT iss.id, iss.assignee_type, iss.assignee_id
    FROM issue iss
    WHERE iss.status NOT IN ('done', 'cancelled')
      AND NOT EXISTS (
          SELECT 1 FROM issue_status s
          WHERE s.workspace_id = iss.workspace_id AND s.key = iss.status
            AND s.category IN ('done', 'closed'))
)
UPDATE inbox_item i SET request_state = 'open', archived = false
WHERE i.request_state IS NULL
  AND i.recipient_type = 'member'
  AND (
    (i.type IN ('app_action_requested', 'app_connect_requested') AND EXISTS (
        SELECT 1 FROM app_action_request r
        WHERE r.id::text = i.details->>'request_id' AND r.status = 'pending'))
    OR
    (i.type = 'issue_assigned' AND EXISTS (
        SELECT 1 FROM open_issue o
        WHERE o.id = i.issue_id AND o.assignee_type = 'member' AND o.assignee_id = i.recipient_id))
    OR
    (i.type = 'mentioned' AND i.details->>'mention_via' = 'member'
     AND EXISTS (SELECT 1 FROM open_issue o WHERE o.id = i.issue_id)
     AND (
        NULLIF(i.details->>'comment_id', '') IS NULL
        OR (EXISTS (SELECT 1 FROM comment q WHERE q.id::text = i.details->>'comment_id')
            AND NOT EXISTS (
                SELECT 1 FROM comment c
                WHERE c.issue_id = i.issue_id
                  AND comment_thread_root_id(c.id) = comment_thread_root_id((i.details->>'comment_id')::uuid)
                  AND (c.resolved_at IS NOT NULL
                       OR (c.author_type = 'member' AND c.author_id = i.recipient_id AND c.created_at > i.created_at))))))
  );
