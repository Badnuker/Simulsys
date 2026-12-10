ALTER TABLE problem_revisions ADD COLUMN visibility TEXT;
UPDATE problem_revisions AS r SET visibility = p.visibility FROM problems AS p WHERE p.id = r.problem_id;
ALTER TABLE problem_revisions ALTER COLUMN visibility SET NOT NULL;
ALTER TABLE problem_revisions ADD CONSTRAINT problem_revisions_visibility_check CHECK (visibility IN ('private', 'public'));
