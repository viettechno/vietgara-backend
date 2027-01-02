-- Release 14.4, platform admin dashboards (FR-ADM-01..03, LLD 13).
--
-- subscription_events (LLD PA8, PA10): subscriptions is updated in place, so a
-- trigger keeps the history of its status and plan changes, in the transaction
-- of the change. It starts from the events License published so far, which
-- outbox_events keeps.
--
-- The platform_*_stats functions (LLD PA7) count across garages. Quotes, repair
-- orders and settlements are protected per garage by row-level security, and
-- the application role may not read them across garages, so each function is a
-- SECURITY DEFINER that answers buckets and counts only, never a row. They leave
-- out the test users (e-mail under test_domain; NULL in production), the
-- platform admins and the members of platform staff groups, with their garages,
-- subscriptions and documents (LLD PA6). A conversion is leaving the trial
-- plan (the plan with trial_days), whatever the status: a lapsed trial can be
-- paid. Buckets are in Vietnam time (PA3);
-- period is 'day', 'month', 'year', or 'all' for one bucket over the range.

CREATE TYPE public.subscription_event_kind AS ENUM ('status', 'plan');

CREATE TABLE public.subscription_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    subscription_id uuid NOT NULL,
    user_id uuid NOT NULL,
    kind public.subscription_event_kind NOT NULL,
    from_status public.subscription_status,
    to_status public.subscription_status,
    from_plan_id uuid,
    to_plan_id uuid,
    occurred_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT subscription_events_kind_check CHECK (
        (kind = 'status' AND from_status IS NOT NULL AND to_status IS NOT NULL AND from_plan_id IS NULL AND to_plan_id IS NULL)
        OR (kind = 'plan' AND from_plan_id IS NOT NULL AND to_plan_id IS NOT NULL AND from_status IS NULL AND to_status IS NULL))
);

ALTER TABLE ONLY public.subscription_events
    ADD CONSTRAINT subscription_events_pkey PRIMARY KEY (id);

CREATE TRIGGER trigger_subscription_events_created_audit BEFORE INSERT ON public.subscription_events FOR EACH ROW EXECUTE FUNCTION public.set_created_audit();

ALTER TABLE ONLY public.subscription_events
    ADD CONSTRAINT subscription_events_subscription_fkey FOREIGN KEY (subscription_id) REFERENCES public.subscriptions(id) ON DELETE CASCADE;

-- The plans of a plan event. Plans are deleted only by the purge of a test
-- deployment's retired test plans: their history goes with them.
ALTER TABLE ONLY public.subscription_events
    ADD CONSTRAINT subscription_events_from_plan_fkey FOREIGN KEY (from_plan_id) REFERENCES public.plans(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.subscription_events
    ADD CONSTRAINT subscription_events_to_plan_fkey FOREIGN KEY (to_plan_id) REFERENCES public.plans(id) ON DELETE CASCADE;

CREATE INDEX idx_subscription_events_kind_occurred ON public.subscription_events USING btree (kind, occurred_at);

-- For the application role, append-only and unreadable: the trigger inserts,
-- the statistics functions read.
REVOKE SELECT, UPDATE, DELETE ON public.subscription_events FROM vietgara_app;

CREATE FUNCTION public.record_subscription_event() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'public'
    AS $$
BEGIN
    IF NEW.status IS DISTINCT FROM OLD.status THEN
        INSERT INTO subscription_events (subscription_id, user_id, kind, from_status, to_status)
        VALUES (NEW.id, NEW.user_id, 'status', OLD.status, NEW.status);
    END IF;

    IF NEW.plan_id IS DISTINCT FROM OLD.plan_id THEN
        INSERT INTO subscription_events (subscription_id, user_id, kind, from_plan_id, to_plan_id)
        VALUES (NEW.id, NEW.user_id, 'plan', OLD.plan_id, NEW.plan_id);
    END IF;

    RETURN NEW;
END
$$;

CREATE TRIGGER trigger_subscriptions_record_event AFTER UPDATE OF status, plan_id ON public.subscriptions
    FOR EACH ROW EXECUTE FUNCTION public.record_subscription_event();

-- The history so far, from the events License published. A plan_changed event
-- is also published on a renewal, with the same plan: only real changes count.
INSERT INTO public.subscription_events (subscription_id, user_id, kind, from_status, to_status, occurred_at)
SELECT (o.payload->>'subscription_id')::uuid, (o.payload->>'user_id')::uuid, 'status',
       (o.payload->>'from')::public.subscription_status, (o.payload->>'to')::public.subscription_status, o.created_at
FROM public.outbox_events o
JOIN public.subscriptions s ON s.id = (o.payload->>'subscription_id')::uuid
WHERE o.event_type = 'subscription.status_changed' AND o.payload->>'from' IS DISTINCT FROM o.payload->>'to';

INSERT INTO public.subscription_events (subscription_id, user_id, kind, from_plan_id, to_plan_id, occurred_at)
SELECT (o.payload->>'subscription_id')::uuid, (o.payload->>'user_id')::uuid, 'plan',
       (o.payload->>'from_plan_id')::uuid, (o.payload->>'plan_id')::uuid, o.created_at
FROM public.outbox_events o
JOIN public.subscriptions s ON s.id = (o.payload->>'subscription_id')::uuid
WHERE o.event_type = 'subscription.plan_changed' AND o.payload->>'from_plan_id' IS DISTINCT FROM o.payload->>'plan_id'
  AND EXISTS (SELECT 1 FROM public.plans p WHERE p.id = (o.payload->>'from_plan_id')::uuid)
  AND EXISTS (SELECT 1 FROM public.plans p WHERE p.id = (o.payload->>'plan_id')::uuid);

-- The users the figures leave out.
CREATE FUNCTION public.platform_stats_excluded_users(test_domain text) RETURNS SETOF uuid
    LANGUAGE sql STABLE
    SET search_path TO 'public'
    AS $$
    SELECT u.id FROM users u
    WHERE test_domain IS NOT NULL AND test_domain <> '' AND right(lower(u.email), length(test_domain) + 1) = '@' || lower(test_domain)
    UNION SELECT a.user_id FROM platform_admins a
    UNION SELECT m.user_id FROM platform_staff_group_members m
$$;

REVOKE ALL ON FUNCTION public.platform_stats_excluded_users(test_domain text) FROM PUBLIC;

-- The buckets of [from_date, to_date): every one, oldest first. period is day,
-- month, year or all (one bucket); anything else has no bucket.
CREATE FUNCTION public.platform_stats_buckets(period text, from_date date, to_date date) RETURNS SETOF date
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT CASE WHEN period = 'all' THEN from_date ELSE b::date END
    FROM generate_series(
        CASE WHEN period = 'all' THEN from_date::timestamp ELSE date_trunc(period, from_date::timestamp) END,
        (to_date - 1)::timestamp,
        -- Any other period has no step, so no bucket.
        CASE period WHEN 'day' THEN interval '1 day' WHEN 'month' THEN interval '1 month'
            WHEN 'year' THEN interval '1 year' WHEN 'all' THEN interval '1000 years' END) AS b
$$;

-- The bucket of a moment, in Vietnam time.
CREATE FUNCTION public.platform_stats_bucket(period text, from_date date, at timestamp with time zone) RETURNS date
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT CASE WHEN period = 'all' THEN from_date
           ELSE date_trunc(period, at AT TIME ZONE 'Asia/Ho_Chi_Minh')::date END
$$;

CREATE FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text)
    RETURNS TABLE(bucket date, new_users bigint, verified_users bigint, new_garages bigint)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    WITH bounds AS (
        SELECT from_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS lo, to_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS hi
    ), excluded AS (
        SELECT * FROM platform_stats_excluded_users(test_domain) AS id
    ), created AS (
        SELECT platform_stats_bucket(period, from_date, u.created_at) AS bucket, count(*) AS n
        FROM users u, bounds
        WHERE u.created_at >= bounds.lo AND u.created_at < bounds.hi AND u.id NOT IN (SELECT id FROM excluded)
        GROUP BY 1
    ), verified AS (
        SELECT platform_stats_bucket(period, from_date, u.email_verified_at) AS bucket, count(*) AS n
        FROM users u, bounds
        WHERE u.email_verified_at >= bounds.lo AND u.email_verified_at < bounds.hi AND u.id NOT IN (SELECT id FROM excluded)
        GROUP BY 1
    ), garages_created AS (
        SELECT platform_stats_bucket(period, from_date, g.created_at) AS bucket, count(*) AS n
        FROM garages g, bounds
        WHERE g.created_at >= bounds.lo AND g.created_at < bounds.hi AND g.user_id NOT IN (SELECT id FROM excluded)
        GROUP BY 1
    )
    SELECT b.bucket, COALESCE(c.n, 0), COALESCE(v.n, 0), COALESCE(g.n, 0)
    FROM platform_stats_buckets(period, from_date, to_date) AS b(bucket)
    LEFT JOIN created c ON c.bucket = b.bucket
    LEFT JOIN verified v ON v.bucket = b.bucket
    LEFT JOIN garages_created g ON g.bucket = b.bucket
    ORDER BY b.bucket
$$;

CREATE FUNCTION public.platform_license_stats(period text, from_date date, to_date date, test_domain text)
    RETURNS TABLE(bucket date, new_trials bigint, conversions bigint, upgrades bigint, downgrades bigint,
                  past_due bigint, suspended bigint, cancelled bigint)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    WITH bounds AS (
        SELECT from_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS lo, to_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS hi
    ), excluded AS (
        SELECT * FROM platform_stats_excluded_users(test_domain) AS id
    ), trials AS (
        SELECT platform_stats_bucket(period, from_date, s.created_at) AS bucket, count(*) AS n
        FROM subscriptions s, bounds
        WHERE s.created_at >= bounds.lo AND s.created_at < bounds.hi AND s.user_id NOT IN (SELECT id FROM excluded)
        GROUP BY 1
    ), statuses AS (
        SELECT platform_stats_bucket(period, from_date, e.occurred_at) AS bucket,
               count(*) FILTER (WHERE e.to_status = 'past_due') AS past_due,
               count(*) FILTER (WHERE e.to_status = 'suspended') AS suspended,
               count(*) FILTER (WHERE e.to_status = 'cancelled') AS cancelled
        FROM subscription_events e, bounds
        WHERE e.kind = 'status' AND e.occurred_at >= bounds.lo AND e.occurred_at < bounds.hi
          AND e.user_id NOT IN (SELECT id FROM excluded)
        GROUP BY 1
    ), plans_changed AS (
        SELECT platform_stats_bucket(period, from_date, e.occurred_at) AS bucket,
               count(*) FILTER (WHERE f.trial_days IS NOT NULL) AS conversions,
               count(*) FILTER (WHERE f.trial_days IS NULL AND t.yearly > f.yearly) AS upgrades,
               count(*) FILTER (WHERE f.trial_days IS NULL AND t.yearly < f.yearly) AS downgrades
        FROM subscription_events e
        CROSS JOIN bounds
        JOIN LATERAL (SELECT p.trial_days, p.price * CASE WHEN p.billing_cycle = 'monthly' THEN 12 ELSE 1 END AS yearly
                      FROM plans p WHERE p.id = e.from_plan_id) f ON true
        JOIN LATERAL (SELECT p.price * CASE WHEN p.billing_cycle = 'monthly' THEN 12 ELSE 1 END AS yearly
                      FROM plans p WHERE p.id = e.to_plan_id) t ON true
        WHERE e.kind = 'plan' AND e.occurred_at >= bounds.lo AND e.occurred_at < bounds.hi
          AND e.user_id NOT IN (SELECT id FROM excluded)
        GROUP BY 1
    )
    SELECT b.bucket, COALESCE(tr.n, 0), COALESCE(pc.conversions, 0), COALESCE(pc.upgrades, 0), COALESCE(pc.downgrades, 0),
           COALESCE(st.past_due, 0), COALESCE(st.suspended, 0), COALESCE(st.cancelled, 0)
    FROM platform_stats_buckets(period, from_date, to_date) AS b(bucket)
    LEFT JOIN trials tr ON tr.bucket = b.bucket
    LEFT JOIN statuses st ON st.bucket = b.bucket
    LEFT JOIN plans_changed pc ON pc.bucket = b.bucket
    ORDER BY b.bucket
$$;

CREATE FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text)
    RETURNS TABLE(bucket date, quotes bigint, repair_orders bigint, settlements bigint, active_garages bigint)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    WITH bounds AS (
        SELECT from_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS lo, to_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS hi
    ), counted AS (
        SELECT g.id FROM garages g WHERE g.user_id NOT IN (SELECT * FROM platform_stats_excluded_users(test_domain))
    ), docs AS (
        SELECT 'quote' AS kind, q.garage_id, q.created_at FROM quotes q, bounds
        WHERE q.created_at >= bounds.lo AND q.created_at < bounds.hi AND q.deleted_at IS NULL
        UNION ALL
        SELECT 'repair_order', r.garage_id, r.created_at FROM repair_orders r, bounds
        WHERE r.created_at >= bounds.lo AND r.created_at < bounds.hi AND r.deleted_at IS NULL
        UNION ALL
        SELECT 'settlement', s.garage_id, s.created_at FROM settlements s, bounds
        WHERE s.created_at >= bounds.lo AND s.created_at < bounds.hi
    ), per_bucket AS (
        SELECT platform_stats_bucket(period, from_date, d.created_at) AS bucket,
               count(*) FILTER (WHERE d.kind = 'quote') AS quotes,
               count(*) FILTER (WHERE d.kind = 'repair_order') AS repair_orders,
               count(*) FILTER (WHERE d.kind = 'settlement') AS settlements,
               count(DISTINCT d.garage_id) AS active_garages
        FROM docs d WHERE d.garage_id IN (SELECT id FROM counted)
        GROUP BY 1
    )
    SELECT b.bucket, COALESCE(p.quotes, 0), COALESCE(p.repair_orders, 0), COALESCE(p.settlements, 0), COALESCE(p.active_garages, 0)
    FROM platform_stats_buckets(period, from_date, to_date) AS b(bucket)
    LEFT JOIN per_bucket p ON p.bucket = b.bucket
    ORDER BY b.bucket
$$;

-- The subscriptions that still give access, by plan and status, now.
CREATE FUNCTION public.platform_subscriptions_now(test_domain text)
    RETURNS TABLE(plan_code text, plan_name text, status text, count bigint)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT p.code::text, p.name::text, s.status::text, count(*)
    FROM subscriptions s JOIN plans p ON p.id = s.plan_id
    WHERE s.status IN ('trial', 'active', 'past_due')
      AND s.user_id NOT IN (SELECT * FROM platform_stats_excluded_users(test_domain))
    GROUP BY p.code, p.name, s.status
    ORDER BY p.code, s.status
$$;

REVOKE ALL ON FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.platform_license_stats(period text, from_date date, to_date date, test_domain text) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.platform_subscriptions_now(test_domain text) FROM PUBLIC;

GRANT ALL ON FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text) TO vietgara_app;
GRANT ALL ON FUNCTION public.platform_license_stats(period text, from_date date, to_date date, test_domain text) TO vietgara_app;
GRANT ALL ON FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text) TO vietgara_app;
GRANT ALL ON FUNCTION public.platform_subscriptions_now(test_domain text) TO vietgara_app;

-- The documents are counted by creation time across garages.
CREATE INDEX idx_quotes_created_at ON public.quotes USING btree (created_at);
CREATE INDEX idx_repair_orders_created_at ON public.repair_orders USING btree (created_at);
CREATE INDEX idx_settlements_created_at ON public.settlements USING btree (created_at);
