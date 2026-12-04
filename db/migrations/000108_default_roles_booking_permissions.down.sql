-- The grants of the booking permissions go, whichever role holds them: the
-- values stay in the enum (see the migration before this one).

DELETE FROM public.role_permissions WHERE permission::text IN ('booking.read', 'booking.write');
