-- The reminder job of Release 14.2 (FR-BKG-06, LLD 12.8, D13, D27): every 15
-- minutes it finds the confirmed bookings that start within the next 24 hours and
-- have no reminder yet. It works across garages, with no tenant in scope, so a
-- SECURITY DEFINER function answers with the garage ids only; the job then reads
-- each garage's bookings in a transaction of that garage. Booking.ReminderDue
-- decides, in code, which of the candidates are reminded (a booking confirmed or
-- moved within 24 hours of its start is not).

CREATE FUNCTION public.booking_reminder_garages(as_of timestamp with time zone) RETURNS SETOF uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT DISTINCT b.garage_id FROM bookings b
    WHERE b.status = 'confirmed' AND b.reminder_sent_at IS NULL
      AND b.starts_at > as_of AND b.starts_at <= as_of + interval '24 hours'
$$;

REVOKE ALL ON FUNCTION public.booking_reminder_garages(as_of timestamp with time zone) FROM PUBLIC;

GRANT ALL ON FUNCTION public.booking_reminder_garages(as_of timestamp with time zone) TO vietgara_app;

CREATE INDEX idx_bookings_reminder ON public.bookings USING btree (starts_at)
    WHERE (status = 'confirmed'::public.booking_status AND reminder_sent_at IS NULL);
