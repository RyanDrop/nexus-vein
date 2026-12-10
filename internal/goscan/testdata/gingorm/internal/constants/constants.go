package constants

const (
	APIPrefix  = "/api/v1"
	OrdersPath = "/orders"
)

// ListPaid is shared by the paid listing and the report.
const ListPaid = "SELECT o.id, o.total, o.customer FROM public.orders o WHERE o.status = 'paid'"
