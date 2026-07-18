-- The outbox services no longer resolve the prepared transactions created by
-- the previous protocol. Refuse the rollout until the old recovery worker has
-- drained them, rather than silently orphaning locks or an uncertain decision.
DO $migration$
BEGIN
    IF EXISTS (
        SELECT 1 FROM application_transactions WHERE completed_at IS NULL
    ) OR EXISTS (
        SELECT 1 FROM pg_prepared_xacts
        WHERE database = current_database() AND gid LIKE 'app:%'
    ) THEN
        RAISE EXCEPTION 'legacy application transactions must be resolved before enabling the outbox workflow';
    END IF;
END
$migration$;
