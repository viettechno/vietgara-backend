-- The hourly cleanup of unverified bookings (Release 14.1) finds them by the end of
-- their hold.

CREATE INDEX idx_bookings_unverified ON public.bookings USING btree (hold_expires_at) WHERE (status = 'pending_verification'::public.booking_status);
