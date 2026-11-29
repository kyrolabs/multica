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
    -- Only the latest assignment row: an issue assigned, reassigned away and
    -- assigned back waits on its current assignment, not the superseded one.
    (i.type = 'issue_assigned' AND EXISTS (
        SELECT 1 FROM open_issue o
        WHERE o.id = i.issue_id AND o.assignee_type = 'member' AND o.assignee_id = i.recipient_id)
     AND NOT EXISTS (
        SELECT 1 FROM inbox_item later
        WHERE later.workspace_id = i.workspace_id AND later.recipient_type = i.recipient_type
          AND later.recipient_id = i.recipient_id AND later.issue_id = i.issue_id
          AND later.type = 'issue_assigned' AND (later.created_at, later.id) > (i.created_at, i.id)))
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

-- A description mention was written with an empty body. Give the open ones
-- the description's paragraphs that name their recipient, so the row shows
-- the question, as rows written from now on do. Paragraphs split on a line
-- break and a blank line that may hold spaces, the rule the listener and the
-- answer card use.
UPDATE inbox_item i SET body = asked.text
FROM (
    SELECT m.id, string_agg(btrim(paragraph), E'\n\n') AS text
    FROM inbox_item m
    JOIN issue iss ON iss.id = m.issue_id,
         regexp_split_to_table(COALESCE(iss.description, ''), '\n\s*\n') AS paragraph
    WHERE m.type = 'mentioned' AND m.request_state = 'open'
      AND NULLIF(m.details->>'comment_id', '') IS NULL
      AND COALESCE(m.body, '') = ''
      AND strpos(paragraph, 'mention://member/' || m.recipient_id::text) > 0
    GROUP BY m.id
) asked
WHERE i.id = asked.id;
