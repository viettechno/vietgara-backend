-- Release 14.0: the booking permissions. A new enum value cannot be used in the
-- transaction that adds it, so the grants to the default roles are the next
-- migration.

ALTER TYPE public.permission ADD VALUE IF NOT EXISTS 'booking.read';
ALTER TYPE public.permission ADD VALUE IF NOT EXISTS 'booking.write';
