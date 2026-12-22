package extract

import "testing"

func TestGoExtractor(t *testing.T) {
	reg := DefaultRegistry()
	src := []byte(`package orders

type Service struct{}

func (s *Service) Charge(id string) error {
	return validateOrder(id)
}

func validateOrder(id string) error {
	return nil
}
`)
	res, ok, err := reg.ExtractFile("orders/service.go", src)
	if err != nil || !ok {
		t.Fatalf("ExtractFile go: ok=%v err=%v", ok, err)
	}
	if len(res.Symbols) != 3 {
		t.Fatalf("expected 3 go symbols, got %d: %+v", len(res.Symbols), res.Symbols)
	}
	if len(res.Edges) != 1 || res.Edges[0].DstName != "validateOrder" {
		t.Fatalf("expected CALLS edge to validateOrder, got %+v", res.Edges)
	}
}

func TestTSXExtractor(t *testing.T) {
	reg := DefaultRegistry()
	src := []byte(`export interface OrderProps { id: string }

export const CheckoutPage = (props: OrderProps) => {
	const total = computeTotal(props.id)
	return <div><OrderSummary total={total} /></div>
}

export function computeTotal(id: string): number {
	return 42
}
`)
	res, ok, err := reg.ExtractFile("web/CheckoutPage.tsx", src)
	if err != nil || !ok {
		t.Fatalf("ExtractFile tsx: ok=%v err=%v", ok, err)
	}
	if len(res.Symbols) != 3 {
		t.Fatalf("expected 3 tsx symbols, got %d: %+v", len(res.Symbols), res.Symbols)
	}
	if res.Symbols[1].Kind != "component" || !res.Symbols[1].Exported {
		t.Fatalf("expected exported component CheckoutPage, got %+v", res.Symbols[1])
	}
	var sawCall, sawRender bool
	for _, e := range res.Edges {
		if e.EdgeType == "CALLS" && e.DstName == "computeTotal" {
			sawCall = true
		}
		if e.EdgeType == "RENDERS" && e.DstName == "OrderSummary" {
			sawRender = true
		}
	}
	if !sawCall || !sawRender {
		t.Fatalf("expected CALLS computeTotal and RENDERS OrderSummary, got %+v", res.Edges)
	}
}

func TestPythonExtractor(t *testing.T) {
	reg := DefaultRegistry()
	src := []byte(`class BillingWorker:
    def charge(self, invoice_id):
        return self._send_stripe(invoice_id)

    def _send_stripe(self, invoice_id):
        return notify_ledger(invoice_id)

def notify_ledger(invoice_id):
    return True
`)
	res, ok, err := reg.ExtractFile("billing/worker.py", src)
	if err != nil || !ok {
		t.Fatalf("ExtractFile py: ok=%v err=%v", ok, err)
	}
	if len(res.Symbols) != 4 {
		t.Fatalf("expected 4 python symbols, got %d: %+v", len(res.Symbols), res.Symbols)
	}
	var sawSelfCall, sawTopCall bool
	for _, e := range res.Edges {
		if e.DstName == "BillingWorker._send_stripe" {
			sawSelfCall = true
		}
		if e.DstName == "notify_ledger" {
			sawTopCall = true
		}
	}
	if !sawSelfCall || !sawTopCall {
		t.Fatalf("expected self call and notify_ledger call, got %+v", res.Edges)
	}
}
