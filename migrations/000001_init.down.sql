BEGIN;

DROP TABLE processing_jobs;
DROP TABLE meetings;
DROP TABLE users;

-- pg_trgm may be shared by other schemas in the same database.

COMMIT;
