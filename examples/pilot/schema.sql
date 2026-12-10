CREATE TABLE public.orders (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    status text NOT NULL,
    total_cents bigint NOT NULL CHECK (total_cents >= 0),
    customer_ref text NOT NULL DEFAULT ''
);
