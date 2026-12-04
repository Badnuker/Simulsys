CREATE TABLE work_unit_retry_receipts (
    lease_id UUID PRIMARY KEY,
    work_unit_id UUID NOT NULL REFERENCES work_units(id) ON DELETE CASCADE,
    node_id UUID NOT NULL REFERENCES judge_nodes(id),
    seq_no BIGINT NOT NULL
);

CREATE INDEX idx_work_unit_retry_receipts_unit ON work_unit_retry_receipts (work_unit_id);
CREATE INDEX idx_work_units_unmatchable ON work_units (unmatchable_since)
    WHERE status = 'Queued' AND unmatchable_since IS NOT NULL;

ALTER TABLE work_units
    DROP CONSTRAINT work_units_diagnostic_overflow_sha256_fkey,
    ADD FOREIGN KEY (diagnostic_overflow_sha256) REFERENCES blob_objects(sha256) ON DELETE SET NULL;
