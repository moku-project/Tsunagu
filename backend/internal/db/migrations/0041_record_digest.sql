-- What a provider's entry looked like when stored, so an import can skip titles whose entry hasn't changed.
ALTER TABLE metadata_records ADD COLUMN digest TEXT NOT NULL DEFAULT '';
