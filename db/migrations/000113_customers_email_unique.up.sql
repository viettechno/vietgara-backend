-- Release 14.0 (FR-CUS-01): a customer's e-mail, compared without case,
-- identifies at most one live customer in a garage, as the phone already does.
-- The migration refuses to run while duplicates exist, and names them so they
-- can be fixed first. The same query is the pre-check of Database Design 11.2:
--
--   SELECT garage_id, lower(email), count(*) FROM customers
--   WHERE deleted_at IS NULL AND email IS NOT NULL
--   GROUP BY garage_id, lower(email) HAVING count(*) > 1;
--
-- customers is under forced row-level security, which only a role that bypasses
-- it (the superuser the migrations run as) sees across garages. Without that
-- role the check cannot see the duplicates, and CREATE INDEX below still refuses
-- to build over them.

DO $$
DECLARE
    dup record;
    listing text := '';
BEGIN
    FOR dup IN
        SELECT garage_id, lower(email) AS email, count(*) AS n
        FROM public.customers
        WHERE deleted_at IS NULL AND email IS NOT NULL
        GROUP BY garage_id, lower(email)
        HAVING count(*) > 1
        ORDER BY garage_id, lower(email)
        LIMIT 20
    LOOP
        listing := listing || format(E'\n  garage %s: %s (%s customers)', dup.garage_id, dup.email, dup.n);
    END LOOP;

    IF listing <> '' THEN
        RAISE EXCEPTION 'customers share an e-mail within a garage; fix them first:%', listing
            USING ERRCODE = 'unique_violation';
    END IF;
END
$$;

CREATE UNIQUE INDEX idx_customers_garage_email_unique ON public.customers USING btree (garage_id, lower((email)::text)) WHERE ((deleted_at IS NULL) AND (email IS NOT NULL));
