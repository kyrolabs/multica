-- Fork-only migration (kyrolabs/multica). Applies the request close rules to
-- the requests that are open now, as the server applies them from now on:
--
-- 1. A comment the recipient typed on the issue after the request answers it
--    (any thread or none); a structured decision is answered in free text
--    with the same comment. The first such comment is the answer. As at run
--    time, these comments answer nothing: a "Close without answer" note, a
--    comment posted by a decision action (its question, an option, a close
--    note), and a comment written in an agent task (source_task_id).
-- 2. A request on an issue in a done or closed status is closed, and its
--    open decision withdrawn.
-- 3. A request written before request_state existed (opened by 759) is closed
--    only when it plainly asks its recipient nothing: no paragraph naming them
--    holds a question mark ("?" ending a sentence, not one inside a link, or
--    "？"), and no paragraph after a mention of them on its own does either.
--    A row whose text does not name its recipient at all is left open.
--
-- Only rows still 'open' are touched, so running this again changes nothing.
-- Answer text follows inbox.AnswerText: whitespace collapsed, 280 characters.

-- answer_comment (in 1a and 1b): the comments that answer at run time. Typed
-- by a member, not written in an agent task, not a close note, and not a
-- decision action's own comment. A decision's question is its comment_id; an
-- option or close note is a reply in its thread written in the transaction
-- that settled it, so its created_at equals the decision's closed_at. A reply
-- that answered a decision in free text matches that test too: it stays out,
-- and the requests it might have answered stay open.

-- 1a. Decisions answered by a later comment of their recipient on the issue.
WITH answer_comment AS (
    SELECT c.id, c.workspace_id, c.issue_id, c.author_id, c.created_at,
           left(btrim(regexp_replace(c.content, '\s+', ' ', 'g')), 280) AS answer
    FROM comment c
    WHERE c.author_type = 'member' AND c.source_task_id IS NULL
      AND btrim(c.content) <> 'Closed without an answer.'
      AND NOT EXISTS (SELECT 1 FROM issue_decision d
                      WHERE d.issue_id = c.issue_id
                        AND (d.comment_id = c.id OR (c.parent_id = d.comment_id AND c.created_at = d.closed_at)))
),
first_answer AS (
    SELECT DISTINCT ON (d.id) d.id, a.answer
    FROM issue_decision d
    JOIN answer_comment a ON a.issue_id = d.issue_id AND a.workspace_id = d.workspace_id
     AND a.author_id = d.recipient_id AND a.created_at > d.created_at
    WHERE d.state = 'open'
    ORDER BY d.id, a.created_at, a.id
)
UPDATE issue_decision d SET state = 'answered', answer = f.answer, closed_at = now()
FROM first_answer f
WHERE d.id = f.id AND d.state = 'open';

-- 1b. Mention requests (decision requests included) answered the same way.
-- 1a's answers set closed_at = now(), after every comment, so they exclude
-- no comment here.
WITH answer_comment AS (
    SELECT c.id, c.workspace_id, c.issue_id, c.author_id, c.created_at,
           left(btrim(regexp_replace(c.content, '\s+', ' ', 'g')), 280) AS answer
    FROM comment c
    WHERE c.author_type = 'member' AND c.source_task_id IS NULL
      AND btrim(c.content) <> 'Closed without an answer.'
      AND NOT EXISTS (SELECT 1 FROM issue_decision d
                      WHERE d.issue_id = c.issue_id
                        AND (d.comment_id = c.id OR (c.parent_id = d.comment_id AND c.created_at = d.closed_at)))
),
first_answer AS (
    SELECT DISTINCT ON (i.id) i.id, a.answer
    FROM inbox_item i
    JOIN answer_comment a ON a.issue_id = i.issue_id AND a.workspace_id = i.workspace_id
     AND a.author_id = i.recipient_id AND a.created_at > i.created_at
    WHERE i.type = 'mentioned' AND i.request_state = 'open' AND i.recipient_type = 'member'
    ORDER BY i.id, a.created_at, a.id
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

-- 3. Old mention rows that plainly ask their recipient nothing. "Old" is
-- before 758 added request_state; a row without its 758 entry is left alone.
-- The text is the comment as it reads now, else the row's own body.
WITH old_request AS (
    SELECT i.id, 'mention://member/' || i.recipient_id::text AS mention,
           COALESCE(c.content, i.body, '') AS content
    FROM inbox_item i
    LEFT JOIN comment c ON c.id = NULLIF(i.details->>'comment_id', '')::uuid
    WHERE i.type = 'mentioned' AND i.request_state = 'open' AND i.recipient_type = 'member'
      AND i.created_at < (SELECT applied_at FROM schema_migrations WHERE version = '758_inbox_item_request_state')
),
paragraph AS (
    SELECT o.id, o.mention, p.text, p.n,
           p.text ~ '\?(\s|$|[])"*_''])' OR strpos(p.text, '？') > 0 AS asks,
           strpos(p.text, o.mention) > 0 AS names,
           btrim(regexp_replace(p.text, '\[[^]]*\]\(mention://[^)]*\)', '', 'g'), E' \t\n:,.-') = '' AS only_mention
    FROM old_request o,
         regexp_split_to_table(o.content, '\n\s*\n') WITH ORDINALITY AS p(text, n)
),
asks_recipient AS (
    SELECT p.id FROM paragraph p
    WHERE (p.names AND p.asks)
       OR (p.names AND p.only_mention AND EXISTS (
              SELECT 1 FROM paragraph q WHERE q.id = p.id AND q.n = p.n + 1 AND q.asks))
),
names_recipient AS (
    SELECT DISTINCT id FROM paragraph WHERE names
)
UPDATE inbox_item i SET request_state = 'closed', request_closed_at = now()
WHERE i.request_state = 'open'
  AND i.id IN (SELECT id FROM names_recipient)
  AND i.id NOT IN (SELECT id FROM asks_recipient);
