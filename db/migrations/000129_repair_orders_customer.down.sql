DROP TRIGGER trigger_repair_orders_customer ON public.repair_orders;
DROP FUNCTION public.set_repair_order_customer();
ALTER TABLE public.repair_orders DROP COLUMN customer_id;
