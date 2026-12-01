-- Fork-only migration (kyrolabs/multica), KYRO-338. Under the old answer rule
-- a member's comment answered all their open requests on the issue. On
-- KYRO-334 that answered two PMU access requests with text Stéphane wrote for
-- other questions:
-- - 06:32 request, answered by his 07:25 comment on ticket size;
-- - 07:41:16 request (the same question asked again), answered by his "1" to
--   the ticket-size question at 07:41:58.
-- Both go back to open. Only these two rows, and only while they still hold
-- those wrong answers (closed before 07:42 UTC), so a real answer given later
-- stays. On any other database this changes nothing.
UPDATE inbox_item i SET request_state = 'open', request_answer = NULL, request_closed_at = NULL
WHERE i.id IN ('01a2304e-774d-78a8-a6a5-51595edd4fc8', '01a2308c-feac-7a23-afcb-dd611f7d66e6')
  AND i.type = 'mentioned' AND i.request_state = 'answered'
  AND i.request_closed_at < '2026-12-01T07:42:00Z'
  AND NOT EXISTS (SELECT 1 FROM issue iss
                  WHERE iss.id = i.issue_id
                    AND (iss.status IN ('done', 'cancelled')
                         OR EXISTS (SELECT 1 FROM issue_status s
                                    WHERE s.workspace_id = iss.workspace_id AND s.key = iss.status
                                      AND s.category IN ('done', 'closed'))));
