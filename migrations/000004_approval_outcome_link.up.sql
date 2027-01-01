-- A page to check the outcome on, e.g. the Vmedis page of a Riset Vmedis
-- call ("periksa di Vmedis"). Empty when there is none.
ALTER TABLE approvals ADD COLUMN outcome_link TEXT NOT NULL DEFAULT '';
