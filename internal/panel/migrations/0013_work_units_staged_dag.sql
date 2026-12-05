-- 0013_work_units_staged_dag.sql
-- Add unit_metadata_json storage and enforce (evaluation_id, stage_id, unit_id) uniqueness
-- for idempotent staged_dag Stage Unit and implicit Aggregate creation.

ALTER TABLE work_units
    ADD COLUMN unit_metadata_json JSONB;

CREATE UNIQUE INDEX idx_work_units_eval_stage_unit
    ON work_units (evaluation_id, stage_id, unit_id);
