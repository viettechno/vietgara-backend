ALTER TABLE public.stock_transactions
    DROP CONSTRAINT stock_transactions_average_cost_after_check,
    DROP CONSTRAINT stock_transactions_unit_cost_check,
    DROP CONSTRAINT stock_transactions_entered_quantity_check,
    DROP CONSTRAINT stock_transactions_quantity_check;
