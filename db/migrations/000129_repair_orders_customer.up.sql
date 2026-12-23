-- Who a repair order was made for (FR-CUS-05, FR-CAPP-02). A vehicle can
-- change owner (FR-CUS-09), so the vehicle's current owner does not answer
-- that; the order and, through it, its settlement and receivable must. The
-- database fills it in, also for the previous release during a rollout or
-- after a rollback.

ALTER TABLE public.repair_orders ADD COLUMN customer_id uuid;

-- The tables force row-level security, which would hide every row from the
-- backfill: lift it for these statements only. The row audit triggers would
-- stamp every row as updated now.
ALTER TABLE public.repair_orders NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.quotes NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.vehicles NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.audit_log NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.settlements NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.receivables NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.repair_orders DISABLE TRIGGER trigger_repair_orders_row_audit;
ALTER TABLE public.receivables DISABLE TRIGGER trigger_receivables_row_audit;

-- The quote's customer; for an order without a quote, whoever owned the
-- vehicle when it was created: the previous owner of the first owner change
-- after that, else the current owner.
UPDATE public.repair_orders ro SET customer_id = COALESCE(
    (SELECT q.customer_id FROM public.quotes q WHERE q.garage_id = ro.garage_id AND q.id = ro.quote_id),
    (SELECT (a.before ->> 'customer_id')::uuid FROM public.audit_log a
        WHERE a.garage_id = ro.garage_id AND a.entity_type = 'vehicle' AND a.entity_id = ro.vehicle_id::text
            AND a.action = 'vehicle.owner_changed' AND a.created_at > ro.created_at
        ORDER BY a.created_at LIMIT 1),
    (SELECT v.customer_id FROM public.vehicles v WHERE v.garage_id = ro.garage_id AND v.id = ro.vehicle_id)
);

-- A receivable took the vehicle's owner at the time it was created, which is
-- not always who the order was made for.
UPDATE public.receivables r SET customer_id = ro.customer_id
FROM public.settlements s
JOIN public.repair_orders ro ON ro.garage_id = s.garage_id AND ro.id = s.repair_order_id
WHERE r.garage_id = s.garage_id AND r.settlement_id = s.id AND r.customer_id IS DISTINCT FROM ro.customer_id;

ALTER TABLE public.receivables ENABLE TRIGGER trigger_receivables_row_audit;
ALTER TABLE public.repair_orders ENABLE TRIGGER trigger_repair_orders_row_audit;
ALTER TABLE public.receivables FORCE ROW LEVEL SECURITY;
ALTER TABLE public.settlements FORCE ROW LEVEL SECURITY;
ALTER TABLE public.audit_log FORCE ROW LEVEL SECURITY;
ALTER TABLE public.vehicles FORCE ROW LEVEL SECURITY;
ALTER TABLE public.quotes FORCE ROW LEVEL SECURITY;
ALTER TABLE public.repair_orders FORCE ROW LEVEL SECURITY;

ALTER TABLE public.repair_orders ALTER COLUMN customer_id SET NOT NULL;

ALTER TABLE ONLY public.repair_orders
    ADD CONSTRAINT repair_orders_garage_customer_fkey FOREIGN KEY (garage_id, customer_id) REFERENCES public.customers(garage_id, id);

CREATE INDEX idx_repair_orders_customer_id ON public.repair_orders USING btree (garage_id, customer_id);

CREATE FUNCTION public.set_repair_order_customer() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.customer_id := COALESCE(
        NEW.customer_id,
        (SELECT q.customer_id FROM public.quotes q WHERE q.garage_id = NEW.garage_id AND q.id = NEW.quote_id),
        (SELECT v.customer_id FROM public.vehicles v WHERE v.garage_id = NEW.garage_id AND v.id = NEW.vehicle_id));
    RETURN NEW;
END;
$$;

CREATE TRIGGER trigger_repair_orders_customer BEFORE INSERT ON public.repair_orders
    FOR EACH ROW EXECUTE FUNCTION public.set_repair_order_customer();
