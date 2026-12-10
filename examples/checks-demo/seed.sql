INSERT INTO public.demo_accounts (display_name)
VALUES ('Acme Cenográfica'), ('Oficina Exemplo');

INSERT INTO public.demo_stores (store_code, store_name)
VALUES ('LUA', 'Loja Lua'), ('SOL', 'Loja Sol');

INSERT INTO public.demo_banks (bank_name)
VALUES ('Banco Cenário'), ('Banco Ilustração');

INSERT INTO public.demo_orders (order_number, account_id, store_id)
VALUES ('DEMO-1001', 1, 1), ('DEMO-1002', 2, 1), ('DEMO-1003', 1, 2);

INSERT INTO public.demo_checks (order_id, bank_id, reference, amount_cents, issued_on, due_on, status)
VALUES
    (1, 1, 'EX-001', 12990, DATE '2026-05-01', DATE '2026-05-10', 'open'),
    (2, 2, 'EX-002', 35200, DATE '2026-05-03', DATE '2026-05-28', 'open'),
    (3, 1, 'EX-003', 8700, DATE '2026-05-02', DATE '2026-05-15', 'cleared');
