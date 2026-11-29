-- Rows written before request_state existed get it from their source as it
-- stands now, so a request already waiting at upgrade is protected from the
-- archive like a new one. Only active rows of members; a row already set is
-- left alone, so running this again changes nothing.
--
-- An app request is open while it is pending; an assignment while the issue
-- is still the recipient's and not done or closed; a mention of the
-- recipient by name while they have not replied in its thread and the thread
-- is not resolved. A mention in the issue description has no thread, so it
-- is open until answered from its card.
UPDATE inbox_item i SET request_state = 'open'
WHERE i.request_state IS NULL
  AND i.archived = false
  AND i.recipient_type = 'member'
  AND (
    (i.type IN ('app_action_requested', 'app_connect_requested') AND EXISTS (
        SELECT 1 FROM app_action_request r
        WHERE r.id::text = i.details->>'request_id' AND r.status = 'pending'))
    OR
    (i.type = 'issue_assigned' AND EXISTS (
        SELECT 1 FROM issue iss
        WHERE iss.id = i.issue_id
          AND iss.assignee_type = 'member' AND iss.assignee_id = i.recipient_id
          AND iss.status NOT IN ('done', 'cancelled')
          AND NOT EXISTS (
              SELECT 1 FROM issue_status s
              WHERE s.workspace_id = iss.workspace_id AND s.key = iss.status
                AND s.category IN ('done', 'closed'))))
    OR
    (i.type = 'mentioned' AND i.details->>'mention_via' = 'member' AND i.issue_id IS NOT NULL AND (
        NULLIF(i.details->>'comment_id', '') IS NULL
        OR (EXISTS (SELECT 1 FROM comment q WHERE q.id::text = i.details->>'comment_id')
            AND NOT EXISTS (
                SELECT 1 FROM comment c
                WHERE c.issue_id = i.issue_id
                  AND comment_thread_root_id(c.id) = comment_thread_root_id((i.details->>'comment_id')::uuid)
                  AND (c.resolved_at IS NOT NULL
                       OR (c.author_type = 'member' AND c.author_id = i.recipient_id AND c.created_at > i.created_at))))))
  );
