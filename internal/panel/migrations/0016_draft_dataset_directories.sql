CREATE TABLE draft_dataset_directories (
    problem_id UUID NOT NULL REFERENCES problems(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    PRIMARY KEY (problem_id, path)
);

CREATE TABLE revision_dataset_directories (
    revision_id UUID NOT NULL REFERENCES problem_revisions(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    PRIMARY KEY (revision_id, path)
);
