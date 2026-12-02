-- Reopens the notice rows kyro_006 turned into updates, and the ones written
-- since: every direct mention row with the notice detail.
UPDATE inbox_item
SET request_state = 'open'
WHERE type = 'mentioned' AND recipient_type = 'member' AND request_state IS NULL
  AND details->>'mention_via' = 'member' AND details->>'notice' = 'true';
