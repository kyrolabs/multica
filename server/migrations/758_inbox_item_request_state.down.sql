ALTER TABLE inbox_item DROP COLUMN IF EXISTS request_closed_at;
ALTER TABLE inbox_item DROP COLUMN IF EXISTS request_answer;
ALTER TABLE inbox_item DROP COLUMN IF EXISTS request_state;
