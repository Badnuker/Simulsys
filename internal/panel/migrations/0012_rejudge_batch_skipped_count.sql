ALTER TABLE rejudge_batches
    ADD COLUMN skipped_count BIGINT NOT NULL DEFAULT 0;
