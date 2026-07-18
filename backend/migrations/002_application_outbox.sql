-- Cross-cell applications use an idempotent workflow instead of PostgreSQL
-- prepared transactions. Existing remote references predate the workflow and
-- are already confirmed; their opening_id and request_digest remain NULL.
ALTER TABLE remote_applications
    ADD COLUMN opening_id uuid,
    ADD COLUMN request_digest bytea CHECK (request_digest IS NULL OR octet_length(request_digest) = 32),
    ADD COLUMN status text NOT NULL DEFAULT 'confirmed'
        CHECK (status IN ('pending', 'confirmed', 'rejected')),
    ADD COLUMN rejection_status integer CHECK (rejection_status IS NULL OR rejection_status BETWEEN 400 AND 599),
    ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now(),
    ADD CHECK (status <> 'pending' OR (opening_id IS NOT NULL AND request_digest IS NOT NULL)),
    ADD CHECK (status <> 'rejected' OR rejection_status IS NOT NULL);

CREATE INDEX remote_applications_pending_idx
    ON remote_applications (updated_at, application_id)
    WHERE status = 'pending';

-- Written in the same local transaction as applications. Delivery is
-- at-least-once; the home cell de-duplicates by application_id.
CREATE TABLE application_outbox (
    event_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id uuid NOT NULL UNIQUE REFERENCES applications (application_id),
    opening_id uuid NOT NULL,
    hub_user_id uuid NOT NULL,
    hub_cell_id text NOT NULL CHECK (hub_cell_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    created_at timestamptz NOT NULL DEFAULT now(),
    attempted_at timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    delivered_at timestamptz
);

CREATE INDEX application_outbox_delivery_idx
    ON application_outbox (created_at, event_id)
    WHERE delivered_at IS NULL;

COMMENT ON TABLE application_transactions IS
    'Legacy prepared-transaction coordinator log retained for audit; unused by application outbox workflow.';
