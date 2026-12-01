-- Fork-only migration (kyrolabs/multica). Applies to the requests open now
-- the one close rule that their stored data can prove: a request on an issue
-- in a done or closed status is closed, and its open structured decision
-- withdrawn.
--
-- The other rules stay with the server, for new writes only:
-- - A comment answers a request only when the member typed it in person
--   (CreateComment's inbox_answers flag). A stored comment does not record
--   that: one written with a member's cloud token reads like one they typed.
--   So no past comment is taken as an answer here.
-- - An old notification is not judged a report from its text: a request such
--   as "Please approve the release. Reply 1 or 2." asks without a "?".
-- Those requests stay open until their recipient answers, closes them, or an
-- agent records an answer given elsewhere (multica inbox answer).
--
-- Only rows still 'open' are touched, so running this again changes nothing.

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
