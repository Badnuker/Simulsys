ALTER TABLE blob_references DROP CONSTRAINT blob_references_owner_type_check;
ALTER TABLE blob_references ADD CONSTRAINT blob_references_owner_type_check CHECK (owner_type IN (
    'dataset_manifest', 'draft_dataset', 'submission_attachment', 'intermediate_artifact',
    'report_attachment', 'report_overflow', 'diagnostic_overflow', 'lease_upload'
));
