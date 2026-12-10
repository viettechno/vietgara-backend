-- find_booking_garage_by_slug: the garage whose public booking page has the slug,
-- when its booking is switched on (LLD 12.2, Release 14.1). A public call has no
-- tenant yet, so it cannot read booking_settings through row-level security: like
-- find_quote_by_public_token, this function does the one lookup. The caller then
-- checks the garage itself (active, licence, plan).

CREATE FUNCTION public.find_booking_garage_by_slug(page_slug text) RETURNS uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT s.garage_id FROM booking_settings s
    WHERE lower(s.slug) = lower(page_slug) AND s.enabled
$$;

REVOKE ALL ON FUNCTION public.find_booking_garage_by_slug(page_slug text) FROM PUBLIC;

GRANT ALL ON FUNCTION public.find_booking_garage_by_slug(page_slug text) TO vietgara_app;
