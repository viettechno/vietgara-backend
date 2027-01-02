-- Back to the functions of migration 132.

DROP FUNCTION IF EXISTS public.platform_garages_at_risk(test_domain text);
DROP FUNCTION IF EXISTS public.platform_signup_funnel(from_date date, to_date date, test_domain text);
DROP FUNCTION IF EXISTS public.platform_activity_stats(period text, from_date date, to_date date, test_domain text);
DROP FUNCTION IF EXISTS public.platform_signup_stats(period text, from_date date, to_date date, test_domain text);
DROP FUNCTION IF EXISTS public.platform_stats_last_transaction(garage uuid);
DROP FUNCTION IF EXISTS public.platform_stats_transactions(lo timestamp with time zone, hi timestamp with time zone);

CREATE OR REPLACE FUNCTION public.platform_stats_buckets(period text, from_date date, to_date date) RETURNS SETOF date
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

REVOKE ALL ON FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text) FROM PUBLIC;
GRANT ALL ON FUNCTION public.platform_signup_stats(period text, from_date date, to_date date, test_domain text) TO vietgara_app;
GRANT ALL ON FUNCTION public.platform_activity_stats(period text, from_date date, to_date date, test_domain text) TO vietgara_app;
