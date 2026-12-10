-- delete_expired_unverified_bookings: removes the bookings that never got verified,
-- once their hold ended before the cutoff (LLD 12.5, D3; Release 14.1). They hold
-- unverified personal data and created no customer, so they are deleted, not kept.
-- The hourly job runs across garages, with no tenant in scope.

CREATE FUNCTION public.delete_expired_unverified_bookings(cutoff timestamp with time zone) RETURNS integer
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    WITH gone AS (
        DELETE FROM bookings
        WHERE status = 'pending_verification' AND hold_expires_at < cutoff
        RETURNING 1
    )
    SELECT count(*)::integer FROM gone
$$;

REVOKE ALL ON FUNCTION public.delete_expired_unverified_bookings(cutoff timestamp with time zone) FROM PUBLIC;

GRANT ALL ON FUNCTION public.delete_expired_unverified_bookings(cutoff timestamp with time zone) TO vietgara_app;
