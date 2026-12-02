-- owner_garage_ids: the ids of every garage of an owner, active or not. Like
-- owner_usage() it sees past the caller's RLS scope, for the platform admin
-- whose approval of a plan change must reach each garage of the owner
-- (Release 12.1: the stock count recommendation).

CREATE FUNCTION public.owner_garage_ids(owner uuid) RETURNS SETOF uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT g.id FROM garages g WHERE g.user_id = owner ORDER BY g.id
$$;

REVOKE ALL ON FUNCTION public.owner_garage_ids(owner uuid) FROM PUBLIC;

GRANT ALL ON FUNCTION public.owner_garage_ids(owner uuid) TO vietgara_app;
