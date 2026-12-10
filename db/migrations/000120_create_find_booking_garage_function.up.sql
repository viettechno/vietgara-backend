-- find_booking_garage: the garage of a booking, for the public verify, resend and
-- manage calls, which know the booking id and no tenant (LLD 12.2, Release 14.1).

CREATE FUNCTION public.find_booking_garage(booking_id uuid) RETURNS uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'public'
    AS $$
    SELECT b.garage_id FROM bookings b WHERE b.id = booking_id
$$;

REVOKE ALL ON FUNCTION public.find_booking_garage(booking_id uuid) FROM PUBLIC;

GRANT ALL ON FUNCTION public.find_booking_garage(booking_id uuid) TO vietgara_app;
