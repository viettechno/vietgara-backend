-- Release 14.3 (LLD 12.11, R2, R5): the bay a booking holds and the staff member
-- who does the work. Both are optional. The bay is a foreign key (bays are
-- deactivated, never deleted). The technician is a user: the application checks
-- that they are an active member of the garage's staff when they are assigned,
-- and one who later leaves stays on the bookings they already have, so the
-- membership is not a foreign key; only the user is, and a deleted user is
-- cleared from the booking.
--
-- The indexes serve the conflict checks, which look for an occupied booking of
-- the same bay or technician around an interval, under the day lock.

ALTER TABLE public.bookings
    ADD COLUMN bay_id uuid,
    ADD COLUMN technician_id uuid;

ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_garage_bay_fkey FOREIGN KEY (garage_id, bay_id) REFERENCES public.bays(garage_id, id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_technician_fkey FOREIGN KEY (technician_id) REFERENCES public.users(id) ON DELETE SET NULL;

CREATE INDEX idx_bookings_garage_bay_starts ON public.bookings USING btree (garage_id, bay_id, starts_at) WHERE (bay_id IS NOT NULL);

CREATE INDEX idx_bookings_garage_technician_starts ON public.bookings USING btree (garage_id, technician_id, starts_at) WHERE (technician_id IS NOT NULL);
