CREATE TABLE draft_dataset_directories (
    problem_id UUID NOT NULL REFERENCES problems(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    PRIMARY KEY (problem_id, path)
);
