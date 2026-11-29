-- Contact requests of the website (G-34, CS-05): platform staff with the new
-- contact_request permissions mark them handled with a note, and a request is
-- deleted 12 months after it was sent.

ALTER TYPE public.platform_permission ADD VALUE IF NOT EXISTS 'contact_request.read';
ALTER TYPE public.platform_permission ADD VALUE IF NOT EXISTS 'contact_request.write';

ALTER TABLE public.contact_requests
    ADD COLUMN note character varying(1000),
    ADD COLUMN staff_updated_by uuid,
    ADD COLUMN staff_updated_at timestamp with time zone;

-- Staff change only how a request was handled; nothing it was sent with.
GRANT UPDATE (note, staff_updated_by, staff_updated_at) ON public.contact_requests TO vietgara_app;

-- The list shows the newest first, per status.
CREATE INDEX idx_contact_requests_status_created ON public.contact_requests USING btree (status, created_at DESC);

-- CS-05: the application role may not delete a request; this function, owned
-- by the migration role, deletes those sent more than 12 months ago and
-- nothing else, and is the only way to. The period is fixed here, not passed
-- by the caller, so the application cannot delete a newer request through it
-- (domain.RetentionMonths is the same period).
CREATE FUNCTION public.purge_contact_requests() RETURNS integer
    LANGUAGE sql SECURITY DEFINER
    SET search_path TO 'public', 'pg_temp'
    AS $$
    WITH deleted AS (
        DELETE FROM public.contact_requests WHERE created_at < now() - interval '12 months' RETURNING 1
    )
    SELECT count(*)::integer FROM deleted;
$$;

REVOKE ALL ON FUNCTION public.purge_contact_requests() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.purge_contact_requests() TO vietgara_app;
