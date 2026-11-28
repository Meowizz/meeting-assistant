BEGIN;

CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE users (
    id text PRIMARY KEY CHECK (btrim(id) <> '')
);

CREATE TABLE meetings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id text NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    file_name text NOT NULL,
    file_data bytea NOT NULL,
    transcript text,
    summary text
);

CREATE TABLE processing_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    meeting_id bigint NOT NULL UNIQUE REFERENCES meetings (id),
    status text NOT NULL DEFAULT 'created' CHECK (
        status IN ('created', 'processing', 'transcribed', 'summarized', 'completed', 'failed')
    ),
    error_message text,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'failed') = (error_message IS NOT NULL))
);

CREATE INDEX meetings_user_created_idx ON meetings (user_id, created_at DESC, id DESC);
CREATE INDEX meetings_transcript_trgm_idx ON meetings USING gin (transcript gin_trgm_ops);
CREATE INDEX processing_jobs_status_id_idx ON processing_jobs (status, id);

COMMIT;
