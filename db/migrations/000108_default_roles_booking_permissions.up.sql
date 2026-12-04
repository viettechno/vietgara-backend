-- Release 14.0 (LLD 12.7, D24): the default roles of every existing owner get
-- the booking permissions, as the roles created from now on do. Manager and
-- Service Advisor read and write bookings, Accountant reads them; Technician and
-- Inventory Staff get neither, and a custom role is not changed.
--
-- role_permissions is under forced row-level security, which only a role that
-- bypasses it (the superuser the migrations run as) can write across owners.

INSERT INTO public.role_permissions (role_id, permission)
SELECT r.id, g.permission::public.permission
FROM public.roles r
JOIN (VALUES
    ('manager', 'booking.read'),
    ('manager', 'booking.write'),
    ('service_advisor', 'booking.read'),
    ('service_advisor', 'booking.write'),
    ('accountant', 'booking.read')
) AS g(default_key, permission) ON r.default_key::text = g.default_key
ON CONFLICT (role_id, permission) DO NOTHING;
