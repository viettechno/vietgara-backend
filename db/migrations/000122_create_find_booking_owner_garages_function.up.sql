-- find_booking_owner_garages: the ids of the garages of the owner whose chain page
-- has the slug, among those whose booking is switched on (LLD 12.6, D15; Release
-- 14.1). A public call has no tenant, so the lookup crosses row-level security
-- here; the caller then checks each garage (active, licence, plan) and reads its
-- card in its own scope.

CREATE FUNCTION public.find_booking_owner_garages(page_slug text) RETURNS SETOF uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT g.id FROM booking_owner_pages p
    JOIN garages g ON g.user_id = p.owner_user_id
    JOIN booking_settings s ON s.garage_id = g.id
    WHERE lower(p.slug) = lower(page_slug) AND s.enabled AND s.slug IS NOT NULL
    ORDER BY g.name, g.id
$$;

REVOKE ALL ON FUNCTION public.find_booking_owner_garages(page_slug text) FROM PUBLIC;

GRANT ALL ON FUNCTION public.find_booking_owner_garages(page_slug text) TO vietgara_app;
