-- Release 14.5, dashboard insights (FR-ADM-04..06, LLD PA13 to PA16).
--
-- A week period (ISO weeks, Monday first), the activated garages and the
-- activation funnel of the sign-ups, the active users of the activity, and the
-- garages at risk. Like the functions of migration 132 these are SECURITY
-- DEFINER, pin search_path, leave out the accounts of PA6 and answer counts;
-- platform_garages_at_risk is the one that names garages and owners, for the
-- staff with garage_directory.read (the handler checks it).
--
-- A transaction is a quote or a repair order not deleted, or a settlement (LLD
-- PA9). A user works in a garage when they created, or were the last to change,
-- one of its quotes, repair orders, repair order lines, settlements or
-- bookings, or recorded one of its settlement payments or stock transactions,
-- and they are its owner or on its staff, so a customer who books is not
-- counted (LLD PA15); rows keep only their last change, so the figure is a
-- lower bound.

CREATE OR REPLACE FUNCTION public.platform_stats_buckets(period text, from_date date, to_date date) RETURNS SETOF date
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT CASE WHEN period = 'all' THEN from_date ELSE b::date END
    FROM generate_series(
        CASE WHEN period = 'all' THEN from_date::timestamp ELSE date_trunc(period, from_date::timestamp) END,
        (to_date - 1)::timestamp,
        -- Any other period has no step, so no bucket.
        CASE period WHEN 'day' THEN interval '1 day' WHEN 'week' THEN interval '1 week'
            WHEN 'month' THEN interval '1 month' WHEN 'year' THEN interval '1 year'
            WHEN 'all' THEN interval '1000 years' END) AS b
$$;

-- The transactions of the counted garages, not deleted, created in [lo, hi).
CREATE FUNCTION public.platform_stats_transactions(lo timestamp with time zone, hi timestamp with time zone)
    RETURNS TABLE(kind text, garage_id uuid, created_at timestamp with time zone)
    LANGUAGE sql STABLE
    SET search_path TO 'public'
    AS $$
    SELECT 'quote', q.garage_id, q.created_at FROM quotes q
    WHERE q.created_at >= lo AND q.created_at < hi AND q.deleted_at IS NULL
    UNION ALL
    SELECT 'repair_order', r.garage_id, r.created_at FROM repair_orders r
    WHERE r.created_at >= lo AND r.created_at < hi AND r.deleted_at IS NULL
    UNION ALL
    SELECT 'settlement', s.garage_id, s.created_at FROM settlements s
    WHERE s.created_at >= lo AND s.created_at < hi
$$;

REVOKE ALL ON FUNCTION public.platform_stats_transactions(lo timestamp with time zone, hi timestamp with time zone) FROM PUBLIC;

-- The last transaction of a garage, or NULL.
CREATE FUNCTION public.platform_stats_last_transaction(garage uuid) RETURNS timestamp with time zone
    LANGUAGE sql STABLE
    SET search_path TO 'public'
    AS $$
    SELECT max(t) FROM (
        SELECT max(q.created_at) AS t FROM quotes q WHERE q.garage_id = garage AND q.deleted_at IS NULL
        UNION ALL SELECT max(r.created_at) FROM repair_orders r WHERE r.garage_id = garage AND r.deleted_at IS NULL
        UNION ALL SELECT max(s.created_at) FROM settlements s WHERE s.garage_id = garage
    ) AS last
$$;

REVOKE ALL ON FUNCTION public.platform_stats_last_transaction(garage uuid) FROM PUBLIC;

DROP FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text);

CREATE FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text)
    RETURNS TABLE(bucket date, new_users bigint, verified_users bigint, new_garages bigint, activated_garages bigint)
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
    ), firsts AS (
        -- The first transaction in the range of each garage that had none before.
        SELECT t.garage_id, min(t.created_at) AS first_at
        FROM bounds, platform_stats_transactions(bounds.lo, bounds.hi) AS t
        GROUP BY t.garage_id
    ), activated AS (
        SELECT platform_stats_bucket(period, from_date, f.first_at) AS bucket, count(*) AS n
        FROM firsts f
        JOIN garages g ON g.id = f.garage_id
        CROSS JOIN bounds
        WHERE g.user_id NOT IN (SELECT id FROM excluded)
          AND NOT EXISTS (SELECT 1 FROM quotes q WHERE q.garage_id = f.garage_id AND q.created_at < bounds.lo AND q.deleted_at IS NULL)
          AND NOT EXISTS (SELECT 1 FROM repair_orders r WHERE r.garage_id = f.garage_id AND r.created_at < bounds.lo AND r.deleted_at IS NULL)
          AND NOT EXISTS (SELECT 1 FROM settlements s WHERE s.garage_id = f.garage_id AND s.created_at < bounds.lo)
        GROUP BY 1
    )
    SELECT b.bucket, COALESCE(c.n, 0), COALESCE(v.n, 0), COALESCE(g.n, 0), COALESCE(a.n, 0)
    FROM platform_stats_buckets(period, from_date, to_date) AS b(bucket)
    LEFT JOIN created c ON c.bucket = b.bucket
    LEFT JOIN verified v ON v.bucket = b.bucket
    LEFT JOIN garages_created g ON g.bucket = b.bucket
    LEFT JOIN activated a ON a.bucket = b.bucket
    ORDER BY b.bucket
$$;

-- The users who signed up in the range, then how many of them reached each
-- step by now; each step counts only the users of the step before (LLD PA14).
CREATE FUNCTION public.platform_signup_funnel(from_date date, to_date date, test_domain text)
    RETURNS TABLE(signed_up bigint, verified bigint, with_garage bigint, with_transaction bigint, converted bigint)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    WITH bounds AS (
        SELECT from_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS lo, to_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS hi
    ), steps AS (
        SELECT u.email_verified_at IS NOT NULL AS verified,
               EXISTS (SELECT 1 FROM garages g WHERE g.user_id = u.id) AS with_garage,
               EXISTS (SELECT 1 FROM garages g WHERE g.user_id = u.id
                       AND platform_stats_last_transaction(g.id) IS NOT NULL) AS with_transaction,
               EXISTS (SELECT 1 FROM subscription_events e JOIN plans p ON p.id = e.from_plan_id
                       WHERE e.user_id = u.id AND e.kind = 'plan' AND p.trial_days IS NOT NULL) AS converted
        FROM users u, bounds
        WHERE u.created_at >= bounds.lo AND u.created_at < bounds.hi
          AND u.id NOT IN (SELECT * FROM platform_stats_excluded_users(test_domain))
    )
    SELECT count(*),
           count(*) FILTER (WHERE verified),
           count(*) FILTER (WHERE verified AND with_garage),
           count(*) FILTER (WHERE verified AND with_garage AND with_transaction),
           count(*) FILTER (WHERE verified AND with_garage AND with_transaction AND converted)
    FROM steps
$$;

DROP FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text);

CREATE FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text)
    RETURNS TABLE(bucket date, quotes bigint, repair_orders bigint, settlements bigint, active_garages bigint, active_users bigint)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    WITH bounds AS (
        SELECT from_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS lo, to_date::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh' AS hi
    ), excluded AS (
        SELECT * FROM platform_stats_excluded_users(test_domain) AS id
    ), counted AS (
        SELECT g.id FROM garages g WHERE g.user_id NOT IN (SELECT id FROM excluded)
    ), per_bucket AS (
        SELECT platform_stats_bucket(period, from_date, d.created_at) AS bucket,
               count(*) FILTER (WHERE d.kind = 'quote') AS quotes,
               count(*) FILTER (WHERE d.kind = 'repair_order') AS repair_orders,
               count(*) FILTER (WHERE d.kind = 'settlement') AS settlements,
               count(DISTINCT d.garage_id) AS active_garages
        FROM bounds, platform_stats_transactions(bounds.lo, bounds.hi) AS d
        WHERE d.garage_id IN (SELECT id FROM counted)
        GROUP BY 1
    ), work AS (
        SELECT x.created_by AS user_id, x.garage_id, x.created_at AS at FROM quotes x, bounds WHERE x.created_at >= bounds.lo AND x.created_at < bounds.hi
        UNION ALL SELECT x.updated_by, x.garage_id, x.updated_at FROM quotes x, bounds WHERE x.updated_at >= bounds.lo AND x.updated_at < bounds.hi
        UNION ALL SELECT x.created_by, x.garage_id, x.created_at FROM repair_orders x, bounds WHERE x.created_at >= bounds.lo AND x.created_at < bounds.hi
        UNION ALL SELECT x.updated_by, x.garage_id, x.updated_at FROM repair_orders x, bounds WHERE x.updated_at >= bounds.lo AND x.updated_at < bounds.hi
        UNION ALL SELECT x.created_by, x.garage_id, x.created_at FROM repair_order_lines x, bounds WHERE x.created_at >= bounds.lo AND x.created_at < bounds.hi
        UNION ALL SELECT x.updated_by, x.garage_id, x.updated_at FROM repair_order_lines x, bounds WHERE x.updated_at >= bounds.lo AND x.updated_at < bounds.hi
        UNION ALL SELECT x.created_by, x.garage_id, x.created_at FROM settlements x, bounds WHERE x.created_at >= bounds.lo AND x.created_at < bounds.hi
        UNION ALL SELECT x.updated_by, x.garage_id, x.updated_at FROM settlements x, bounds WHERE x.updated_at >= bounds.lo AND x.updated_at < bounds.hi
        UNION ALL SELECT x.created_by, x.garage_id, x.created_at FROM bookings x, bounds WHERE x.created_at >= bounds.lo AND x.created_at < bounds.hi
        UNION ALL SELECT x.updated_by, x.garage_id, x.updated_at FROM bookings x, bounds WHERE x.updated_at >= bounds.lo AND x.updated_at < bounds.hi
        UNION ALL SELECT x.created_by, x.garage_id, x.created_at FROM settlement_payments x, bounds WHERE x.created_at >= bounds.lo AND x.created_at < bounds.hi
        UNION ALL SELECT x.created_by, x.garage_id, x.created_at FROM stock_transactions x, bounds WHERE x.created_at >= bounds.lo AND x.created_at < bounds.hi
    ), users_per_bucket AS (
        SELECT platform_stats_bucket(period, from_date, w.at) AS bucket, count(DISTINCT w.user_id) AS active_users
        FROM work w
        WHERE w.user_id IS NOT NULL AND w.user_id NOT IN (SELECT id FROM excluded) AND w.garage_id IN (SELECT id FROM counted)
          AND (EXISTS (SELECT 1 FROM garages g WHERE g.id = w.garage_id AND g.user_id = w.user_id)
               OR EXISTS (SELECT 1 FROM garage_staff gs WHERE gs.garage_id = w.garage_id AND gs.user_id = w.user_id))
        GROUP BY 1
    )
    SELECT b.bucket, COALESCE(p.quotes, 0), COALESCE(p.repair_orders, 0), COALESCE(p.settlements, 0),
           COALESCE(p.active_garages, 0), COALESCE(u.active_users, 0)
    FROM platform_stats_buckets(period, from_date, to_date) AS b(bucket)
    LEFT JOIN per_bucket p ON p.bucket = b.bucket
    LEFT JOIN users_per_bucket u ON u.bucket = b.bucket
    ORDER BY b.bucket
$$;

-- The garages to call (LLD PA16): active, of a subscription that still gives
-- access, with no transaction 7 days after they were created, or none for 14
-- days. Unordered; the caller sorts and pages.
CREATE FUNCTION public.platform_garages_at_risk(test_domain text)
    RETURNS TABLE(garage_id text, garage_name text, owner_name text, owner_email text, plan_name text,
                  subscription_status text, period_end timestamp with time zone,
                  garage_created_at timestamp with time zone, last_transaction_at timestamp with time zone, reason text)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT * FROM (
        SELECT g.id::text, g.name::text, u.full_name::text, u.email::text, p.name::text, s.status::text,
               s.current_period_end, g.created_at, l.at,
               CASE WHEN l.at IS NULL AND g.created_at <= now() - interval '7 days' THEN 'no_transaction_yet'
                    WHEN l.at <= now() - interval '14 days' THEN 'inactive' END AS reason
        FROM garages g
        JOIN users u ON u.id = g.user_id
        JOIN subscriptions s ON s.user_id = g.user_id
        JOIN plans p ON p.id = s.plan_id
        CROSS JOIN LATERAL (SELECT platform_stats_last_transaction(g.id) AS at) l
        WHERE g.status = 'active' AND s.status IN ('trial', 'active', 'past_due')
          AND g.user_id NOT IN (SELECT * FROM platform_stats_excluded_users(test_domain))
    ) AS r
    WHERE r.reason IS NOT NULL
$$;

REVOKE ALL ON FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.platform_signup_funnel(from_date date, to_date date, test_domain text) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.platform_garages_at_risk(test_domain text) FROM PUBLIC;

GRANT ALL ON FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text) TO vietgara_app;
GRANT ALL ON FUNCTION public.platform_signup_funnel(from_date date, to_date date, test_domain text) TO vietgara_app;
GRANT ALL ON FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text) TO vietgara_app;
GRANT ALL ON FUNCTION public.platform_garages_at_risk(test_domain text) TO vietgara_app;
