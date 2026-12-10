-- count_open_bookings_by_contact: the verified open bookings of a contact across
-- every garage, for the platform limit (LLD 12.6, D17; Release 14.1). A booking is
-- verified and open when it is requested or confirmed and starts after as_of.
-- exclude_id leaves out the booking being verified, which is the candidate (D18).

CREATE FUNCTION public.count_open_bookings_by_contact(hash bytea, exclude_id uuid, as_of timestamp with time zone) RETURNS integer
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT count(*)::integer FROM bookings b
    WHERE b.contact_hash = hash
      AND b.status IN ('requested', 'confirmed')
      AND b.starts_at > as_of
      AND (exclude_id IS NULL OR b.id <> exclude_id)
$$;

REVOKE ALL ON FUNCTION public.count_open_bookings_by_contact(hash bytea, exclude_id uuid, as_of timestamp with time zone) FROM PUBLIC;

GRANT ALL ON FUNCTION public.count_open_bookings_by_contact(hash bytea, exclude_id uuid, as_of timestamp with time zone) TO vietgara_app;
