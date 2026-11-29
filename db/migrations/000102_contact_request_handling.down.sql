-- Rolling back forgets how requests were handled. The two permission values
-- stay in the enum (Postgres cannot drop one); grants of them are removed.

DROP FUNCTION public.purge_contact_requests(timestamp with time zone);

DROP INDEX public.idx_contact_requests_status_created;

REVOKE UPDATE (note, staff_updated_by, staff_updated_at) ON public.contact_requests FROM vietgara_app;

ALTER TABLE public.contact_requests
    DROP COLUMN staff_updated_at,
    DROP COLUMN staff_updated_by,
    DROP COLUMN note;

DELETE FROM public.platform_role_permissions WHERE permission::text IN ('contact_request.read', 'contact_request.write');
