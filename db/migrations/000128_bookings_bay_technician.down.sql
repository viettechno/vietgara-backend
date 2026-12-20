-- Dropping the columns drops their foreign key and indexes.
ALTER TABLE public.bookings
    DROP COLUMN IF EXISTS technician_id,
    DROP COLUMN IF EXISTS bay_id;
