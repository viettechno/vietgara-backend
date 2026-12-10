-- Release 14.1 (FR-BKG-10): the photos a customer adds to a booking are files of
-- kind booking_photo, with entity_type 'booking'. A new enum value cannot be used
-- in the transaction that adds it, so it has a migration of its own.

ALTER TYPE public.file_kind ADD VALUE IF NOT EXISTS 'booking_photo';
