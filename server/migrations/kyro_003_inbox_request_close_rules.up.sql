-- Fork-only migration (kyrolabs/multica). Applies the request close rules to
-- the requests that are open now, as the listeners apply them from now on:
--
-- 1. A comment by the recipient on the issue, posted after the request,
--    answers it (any thread or none). A structured decision is answered in
--    free text with the same comment. The first such comment is the answer.
-- 2. A request on an issue in a done or closed status is closed, and its
--    open decision withdrawn.
-- 3. A request written before request_state existed (opened by 759) stays
--    open only when the paragraph that names its recipient asks something
--    (holds a "?"). Old notifications that only report are closed.
--
-- Only rows still 'open' are touched, so running this again changes nothing.
-- Answer text follows inbox.AnswerText: whitespace collapsed, 280 characters.

-- 1a. Decisions answered by a later comment of their recipient on the issue.
WITH first_answer AS (
    SELECT DISTINCT ON (d.id) d.id,
           left(btrim(regexp_replace(c.content, '\s+', ' ', 'g')), 280) AS answer
    FROM issue_decision d
    JOIN comment c ON c.issue_id = d.issue_id AND c.workspace_id = d.workspace_id
     AND c.author_type = 'member' AND c.author_id = d.recipient_id
     AND c.created_at > d.created_at AND c.id <> d.comment_id
    WHERE d.state = 'open'
    ORDER BY d.id, c.created_at, c.id
)
UPDATE issue_decision d SET state = 'answered', answer = f.answer, closed_at = now()
FROM first_answer f
WHERE d.id = f.id AND d.state = 'open';

-- 1b. Mention requests (decision requests included) answered the same way.
WITH first_answer AS (
    SELECT DISTINCT ON (i.id) i.id,
           left(btrim(regexp_replace(c.content, '\s+', ' ', 'g')), 280) AS answer
    FROM inbox_item i
    JOIN comment c ON c.issue_id = i.issue_id AND c.workspace_id = i.workspace_id
     AND c.author_type = 'member' AND c.author_id = i.recipient_id
     AND c.created_at > i.created_at
    WHERE i.type = 'mentioned' AND i.request_state = 'open' AND i.recipient_type = 'member'
    ORDER BY i.id, c.created_at, c.id
)
UPDATE inbox_item i SET request_state = 'answered', request_answer = f.answer, request_closed_at = now()
FROM first_answer f
WHERE i.id = f.id AND i.request_state = 'open';

-- 2. Requests on issues in a done or closed status.
WITH closed_issue AS (
    SELECT iss.id FROM issue iss
    WHERE iss.status IN ('done', 'cancelled')
       OR EXISTS (SELECT 1 FROM issue_status s
                  WHERE s.workspace_id = iss.workspace_id AND s.key = iss.status
                    AND s.category IN ('done', 'closed'))
)
UPDATE issue_decision d SET state = 'withdrawn', closed_at = now()
WHERE d.state = 'open' AND d.issue_id IN (SELECT id FROM closed_issue);

WITH closed_issue AS (
    SELECT iss.id FROM issue iss
    WHERE iss.status IN ('done', 'cancelled')
       OR EXISTS (SELECT 1 FROM issue_status s
                  WHERE s.workspace_id = iss.workspace_id AND s.key = iss.status
                    AND s.category IN ('done', 'closed'))
)
UPDATE inbox_item i SET request_state = 'closed', request_closed_at = now()
WHERE i.type = 'mentioned' AND i.request_state = 'open'
  AND i.issue_id IN (SELECT id FROM closed_issue);

-- 3. Old mention rows that ask nothing of their recipient. "Old" is before
-- 758 added request_state; a row without its 758 entry is left alone.
UPDATE inbox_item i SET request_state = 'closed', request_closed_at = now()
WHERE i.type = 'mentioned' AND i.request_state = 'open'
  AND i.created_at < (SELECT applied_at FROM schema_migrations WHERE version = '758_inbox_item_request_state')
  AND NOT EXISTS (
      SELECT 1 FROM regexp_split_to_table(COALESCE(i.body, ''), '\n\s*\n') AS paragraph
      WHERE strpos(paragraph, 'mention://member/' || i.recipient_id::text) > 0
        AND strpos(paragraph, '?') > 0);
