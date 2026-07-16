CREATE TABLE hub_users (
    hub_user_id uuid PRIMARY KEY
);

CREATE TABLE orgs (
    org_id uuid PRIMARY KEY
);

CREATE TABLE org_users (
    org_user_id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES orgs (org_id)
);

CREATE INDEX org_users_org_id_idx ON org_users (org_id);

CREATE TABLE openings (
    opening_id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES orgs (org_id),
    title text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200),
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'closed')),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX openings_org_id_idx ON openings (org_id);

-- The complete, authoritative Application lives only with its Opening.
-- hub_user_id deliberately has no local FK because the user may be remote.
CREATE TABLE applications (
    application_id uuid PRIMARY KEY,
    opening_id uuid NOT NULL REFERENCES openings (opening_id),
    hub_user_id uuid NOT NULL,
    hub_cell_id text NOT NULL CHECK (hub_cell_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (opening_id, hub_user_id)
);

CREATE INDEX applications_hub_user_idx
    ON applications (hub_cell_id, hub_user_id, created_at DESC, application_id);

-- A home-cell lookup reference, not a copy of the Application. hub_user_id is
-- required to answer "my applications" without scanning every user's IDs.
CREATE TABLE remote_applications (
    application_id uuid PRIMARY KEY,
    hub_user_id uuid NOT NULL REFERENCES hub_users (hub_user_id),
    opening_cell_id text NOT NULL CHECK (opening_cell_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX remote_applications_hub_user_idx
    ON remote_applications (hub_user_id, created_at DESC, application_id);

-- The coordinator decision is written outside either prepared transaction.
-- Once decision='commit' is durable, recovery must only commit; before that,
-- the transaction is presumed aborted.
CREATE TABLE application_transactions (
    gid text PRIMARY KEY CHECK (gid ~ '^app:[0-9a-f-]{36}$'),
    application_id uuid NOT NULL UNIQUE,
    hub_user_id uuid NOT NULL REFERENCES hub_users (hub_user_id),
    opening_cell_id text NOT NULL CHECK (opening_cell_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    request_digest bytea NOT NULL CHECK (octet_length(request_digest) = 32),
    decision text CHECK (decision IN ('commit', 'abort')),
    completed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (completed_at IS NULL OR decision IS NOT NULL)
);

CREATE INDEX application_transactions_recovery_idx
    ON application_transactions (created_at) WHERE completed_at IS NULL;

DO $seed$
DECLARE
    cell_id text := current_setting('app.cell_id', true);
    seed_test_data boolean := COALESCE(NULLIF(current_setting('app.seed_test_data', true), ''), 'false')::boolean;
    hub_user_id uuid;
    org_id uuid;
    org_user_id uuid;
    opening_id uuid;
BEGIN
    IF NOT seed_test_data THEN
        RETURN;
    END IF;

    SELECT CASE cell_id
        WHEN 'ind1' THEN '11111111-1111-4111-8111-111111111111'::uuid
        WHEN 'deu1' THEN '11111111-1111-4111-8111-222222222222'::uuid
        WHEN 'usa1' THEN '11111111-1111-4111-8111-333333333333'::uuid
        ELSE NULL
    END INTO hub_user_id;
    SELECT CASE cell_id
        WHEN 'ind1' THEN '22222222-2222-4222-8222-111111111111'::uuid
        WHEN 'deu1' THEN '22222222-2222-4222-8222-222222222222'::uuid
        WHEN 'usa1' THEN '22222222-2222-4222-8222-333333333333'::uuid
        ELSE NULL
    END INTO org_id;
    SELECT CASE cell_id
        WHEN 'ind1' THEN '33333333-3333-4333-8333-111111111111'::uuid
        WHEN 'deu1' THEN '33333333-3333-4333-8333-222222222222'::uuid
        WHEN 'usa1' THEN '33333333-3333-4333-8333-333333333333'::uuid
        ELSE NULL
    END INTO org_user_id;
    SELECT CASE cell_id
        WHEN 'ind1' THEN '44444444-4444-4444-8444-111111111111'::uuid
        WHEN 'deu1' THEN '44444444-4444-4444-8444-222222222222'::uuid
        WHEN 'usa1' THEN '44444444-4444-4444-8444-333333333333'::uuid
        ELSE NULL
    END INTO opening_id;

    IF hub_user_id IS NULL THEN
        RAISE EXCEPTION 'no test seed identities are defined for cell %', cell_id;
    END IF;

    INSERT INTO hub_users VALUES (hub_user_id);
    INSERT INTO orgs VALUES (org_id);
    INSERT INTO org_users VALUES (org_user_id, org_id);
    INSERT INTO openings (opening_id, org_id, title)
    VALUES (opening_id, org_id, 'Test opening for ' || cell_id);
END
$seed$;
