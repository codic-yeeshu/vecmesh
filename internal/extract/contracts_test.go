package extract

import (
	"testing"

	"github.com/codic-yeeshu/vecmesh/internal/store"
)

func TestNormalizeHTTPPath(t *testing.T) {
	cases := []struct {
		raw      string
		wantPath string
		wantHint string
		wantOK   bool
	}{
		{"/api/v1/orders/${id}?expand=items", "/api/v1/orders/{param}", "", true},
		{"/api/v1/orders/:id", "/api/v1/orders/{param}", "", true},
		{"/api/v1/orders/{order_id}/", "/api/v1/orders/{param}", "", true},
		{"/api/v1/orders/<int:id>", "/api/v1/orders/{param}", "", true},
		{"/api/orders/[id]", "/api/orders/{param}", "", true},
		{"${process.env.ORDER_API_URL}/api/v1/orders/${orderId}", "/api/v1/orders/{param}", "ORDER_API_URL", true},
		{"https://billing.internal/internal/charge?dry=1", "/internal/charge", "https://billing.internal", true},
		{"not a path", "", "", false},
	}
	for _, tc := range cases {
		got, hint, ok := NormalizeHTTPPath(tc.raw)
		if ok != tc.wantOK || got != tc.wantPath || hint != tc.wantHint {
			t.Errorf("NormalizeHTTPPath(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.raw, got, hint, ok, tc.wantPath, tc.wantHint, tc.wantOK)
		}
	}
}

func TestContractExtractorsAcrossLanguagesAndSpecs(t *testing.T) {
	reg := DefaultRegistry()

	// 1. TS/JS: Next.js App Router + fetch + axios + NestJS + tRPC
	nextRoute := []byte("export async function POST(req: Request) { return Response.json({ok:true}) }\n")
	res, ok, err := reg.ExtractFile("src/app/api/orders/[id]/route.ts", nextRoute)
	if err != nil || !ok || !hasContract(res.Contracts, "provides", "http", "POST", "/api/orders/{param}") {
		t.Fatalf("Next.js App Router contract missing: %+v (err=%v)", res.Contracts, err)
	}

	tsClient := []byte(`
export async function submitOrder(id: string) {
  await fetch(` + "`${process.env.ORDER_API_URL}/api/orders/${id}`" + `, {
    method: 'POST',
  });
  await axios.delete('/api/orders/' + id);
  return trpc.order.create.useMutation();
}
`)
	res, ok, err = reg.ExtractFile("src/api/orders.ts", tsClient)
	if err != nil || !ok {
		t.Fatalf("TS client extract failed: %v", err)
	}
	if !hasContract(res.Contracts, "consumes", "http", "POST", "/api/orders/{param}") {
		t.Fatalf("missing TS fetch POST contract: %+v", res.Contracts)
	}
	if !hasContract(res.Contracts, "consumes", "rpc", "MUTATION", "trpc:order.create") {
		t.Fatalf("missing tRPC contract: %+v", res.Contracts)
	}

	nestSrc := []byte(`
@Controller('payments')
export class PaymentsController {
  @Post(':id/refund')
  refund() {}
}
`)
	res, _, _ = reg.ExtractFile("src/payments.controller.ts", nestSrc)
	if !hasContract(res.Contracts, "provides", "http", "POST", "/payments/{param}/refund") {
		t.Fatalf("missing NestJS contract: %+v", res.Contracts)
	}

	// 2. Go: Gin group + net/http Go 1.22 + http.NewRequest + gRPC
	goSrc := []byte(`package orders
import "net/http"
func Register(r *Router) {
	v1 := r.Group("/api/v1")
	v1.POST("/orders/:id", CreateOrder)
	http.HandleFunc("GET /health", Health)
	RegisterOrderServiceServer(srv, impl)
}
func callBilling() {
	req, _ := http.NewRequest("POST", "https://billing.internal/internal/charge", nil)
	_ = req
	_ = NewBillingServiceClient(conn)
}
`)
	res, ok, err = reg.ExtractFile("internal/orders/routes.go", goSrc)
	if err != nil || !ok {
		t.Fatalf("Go contract extract failed: %v", err)
	}
	for _, want := range []struct{ dir, proto, method, target string }{
		{"provides", "http", "POST", "/api/v1/orders/{param}"},
		{"provides", "http", "GET", "/health"},
		{"provides", "grpc", "RPC", "grpc:orderservice"},
		{"consumes", "http", "POST", "/internal/charge"},
		{"consumes", "grpc", "RPC", "grpc:billingservice"},
	} {
		if !hasContract(res.Contracts, want.dir, want.proto, want.method, want.target) {
			t.Fatalf("missing Go contract %+v in %+v", want, res.Contracts)
		}
	}

	// 3. Python: FastAPI + httpx + Kafka + Celery + Django urls.py
	pySrc := []byte(`
router = APIRouter(prefix="/internal")

@router.post("/charge")
def charge_card():
    httpx.post("https://ledger.internal/entries")
    producer.send("billing.charged")
    send_receipt.delay()

consumer = KafkaConsumer("order.created")

@celery.task
def send_receipt():
    pass
`)
	res, ok, err = reg.ExtractFile("billing/routes.py", pySrc)
	if err != nil || !ok {
		t.Fatalf("Python contract extract failed: %v", err)
	}
	for _, want := range []struct{ dir, proto, method, target string }{
		{"provides", "http", "POST", "/internal/charge"},
		{"consumes", "http", "POST", "/entries"},
		{"consumes", "queue", "PUBLISH", "topic:billing.charged"},
		{"provides", "queue", "SUBSCRIBE", "topic:order.created"},
		{"provides", "queue", "TASK", "task:send_receipt"},
		{"consumes", "queue", "TASK", "task:send_receipt"},
	} {
		if !hasContract(res.Contracts, want.dir, want.proto, want.method, want.target) {
			t.Fatalf("missing Python contract %+v in %+v", want, res.Contracts)
		}
	}

	djangoURLs := []byte(`urlpatterns = [path("api/invoices/<int:id>/", views.detail)]`)
	res, _, _ = reg.ExtractFile("billing/urls.py", djangoURLs)
	if !hasContract(res.Contracts, "provides", "http", "ANY", "/api/invoices/{param}") {
		t.Fatalf("missing Django urls.py contract: %+v", res.Contracts)
	}

	// 4. Protocol specs: OpenAPI, Protobuf, GraphQL, SQL, Prisma
	openapi := []byte("openapi: 3.0.0\npaths:\n  /api/orders/{id}:\n    get:\n      summary: get order\n")
	res, _, _ = reg.ExtractFile("openapi.yaml", openapi)
	if !hasContract(res.Contracts, "provides", "http", "GET", "/api/orders/{param}") {
		t.Fatalf("missing OpenAPI contract: %+v", res.Contracts)
	}

	proto := []byte("service Billing {\n  rpc Charge(ChargeReq) returns (ChargeResp);\n}\n")
	res, _, _ = reg.ExtractFile("proto/billing.proto", proto)
	if !hasContract(res.Contracts, "provides", "grpc", "RPC", "grpc:billing/charge") {
		t.Fatalf("missing Protobuf contract: %+v", res.Contracts)
	}

	gql := []byte("type Mutation {\n  createOrder(input: OrderInput!): Order\n}\n")
	res, _, _ = reg.ExtractFile("schema.graphql", gql)
	if !hasContract(res.Contracts, "provides", "graphql", "MUTATION", "createorder") {
		t.Fatalf("missing GraphQL contract: %+v", res.Contracts)
	}

	sqlSpec := []byte("CREATE TABLE IF NOT EXISTS invoices (id INT PRIMARY KEY);\n")
	res, _, _ = reg.ExtractFile("migrations/001.sql", sqlSpec)
	if !hasContract(res.Contracts, "provides", "db", "TABLE", "table:invoices") {
		t.Fatalf("missing SQL contract: %+v", res.Contracts)
	}

	prisma := []byte("model Payment {\n  id Int @id\n}\n")
	res, _, _ = reg.ExtractFile("prisma/schema.prisma", prisma)
	if !hasContract(res.Contracts, "provides", "db", "TABLE", "table:payment") {
		t.Fatalf("missing Prisma contract: %+v", res.Contracts)
	}
}

func hasContract(cs []store.ContractRecord, dir, proto, method, target string) bool {
	for _, c := range cs {
		if c.Direction == dir && c.Protocol == proto && c.Method == method && c.NormalizedTarget == target {
			return true
		}
	}
	return false
}
