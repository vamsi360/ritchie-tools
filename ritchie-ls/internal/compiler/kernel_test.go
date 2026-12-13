package compiler

import (
	"reflect"
	"testing"
)

func TestParseKernelIR_CatalogWithPrintBarrier(t *testing.T) {
	ir := `Missing! {
    String item
}

@Catalog {}

@Catalog.price(String item) -> Decimal {
    r::Clock.sleep(50ms)
    [String: Decimal] prices = ["tea": 3.50, "cake": 4.25]
    match {
        case has(prices, item) => { return prices[item] }
    }
    return Missing! { item: item }
}

main() {
    future<Decimal> tea, scone, cake
    DateTime start = r::Clock.time()
    {
        tea = send @Catalog.price("tea") {
            case Missing! => 0.00
        }
        join
        print("tea is computed")
        scone = send @Catalog.price("scone") {
            case Missing! => 0.00
        }
        cake = send @Catalog.price("cake") {
            case Missing! => 0.00
        }
        join
        print(f"total {wait tea + wait scone + wait cake}")
    }
    print(f"elapsed time: {r::Clock.time() - start}")
}
`
	info := ParseKernelIR(ir)
	if !info.HasJoin {
		t.Fatalf("expected HasJoin=true")
	}
	mainFn := info.FuncFor("main", "")
	if mainFn == nil {
		t.Fatalf("expected main KernelFunc, got %+v", info.Funcs)
	}
	for _, v := range []string{"tea", "scone", "cake"} {
		if mainFn.Futures[v] != "future<Decimal>" {
			t.Errorf("expected future<Decimal> for %s, got %q", v, mainFn.Futures[v])
		}
		if mainFn.SendTargets[v] != "@Catalog.price" {
			t.Errorf("expected @Catalog.price for %s, got %q", v, mainFn.SendTargets[v])
		}
	}

	if len(mainFn.Events) != 5 {
		t.Fatalf("expected 5 events (send tea, join print, send scone, send cake, join print total), got %d: %+v", len(mainFn.Events), mainFn.Events)
	}

	// Event 0: send tea
	if !mainFn.Events[0].HasSend || mainFn.Events[0].SendVar != "tea" || mainFn.Events[0].HasWait {
		t.Errorf("event 0 mismatch: %+v", mainFn.Events[0])
	}
	// Event 1: join before print("tea is computed") awaits ONLY tea
	if !mainFn.Events[1].HasWait || !mainFn.Events[1].IsJoin || !reflect.DeepEqual(mainFn.Events[1].Awaited, []string{"tea"}) {
		t.Errorf("event 1 mismatch (expected join waiting on [tea]): %+v", mainFn.Events[1])
	}
	// Event 2: send scone
	if !mainFn.Events[2].HasSend || mainFn.Events[2].SendVar != "scone" || mainFn.Events[2].HasWait {
		t.Errorf("event 2 mismatch: %+v", mainFn.Events[2])
	}
	// Event 3: send cake
	if !mainFn.Events[3].HasSend || mainFn.Events[3].SendVar != "cake" || mainFn.Events[3].HasWait {
		t.Errorf("event 3 mismatch: %+v", mainFn.Events[3])
	}
	// Event 4: join before print(f"total ...") awaits ONLY scone, cake (tea was already awaited!)
	if !mainFn.Events[4].HasWait || !mainFn.Events[4].IsJoin || !reflect.DeepEqual(mainFn.Events[4].Awaited, []string{"scone", "cake"}) {
		t.Errorf("event 4 mismatch (expected join waiting on [scone cake]): %+v", mainFn.Events[4])
	}
}

func TestParseKernelIR_InlineFuturesAndFIFO(t *testing.T) {
	ir := `main() {
    future<Int> a = send @Svc.get(1)
    future<Int> b = send @Svc.get(2)
    Int x = wait b + 1
    Int y = wait a + 1
    join
    print(x + y)
}
`
	info := ParseKernelIR(ir)
	mainFn := info.FuncFor("main", "")
	if mainFn == nil {
		t.Fatalf("expected main KernelFunc")
	}
	if len(mainFn.Events) != 3 {
		t.Fatalf("expected 3 events (send a, send b, wait [a, b]), got %d: %+v", len(mainFn.Events), mainFn.Events)
	}
	if !reflect.DeepEqual(mainFn.Events[2].Awaited, []string{"a", "b"}) {
		t.Errorf("expected FIFO wait [a b] on `wait b`, got %+v", mainFn.Events[2].Awaited)
	}
}

func TestParseKernelIR_SendWithWaitArg(t *testing.T) {
	ir := `reading(Int id) -> Int {
    future<Int> lv = send @Gauge.level(id)
    future<Int> tr = send @Gauge.trend(wait lv)
    join
    return wait lv + wait tr
}
`
	info := ParseKernelIR(ir)
	fn := info.FuncFor("reading", "")
	if fn == nil {
		t.Fatalf("expected reading KernelFunc")
	}
	if len(fn.Events) != 3 {
		t.Fatalf("expected 3 events, got %d: %+v", len(fn.Events), fn.Events)
	}
	// Event 1: send tr with wait lv in arg -> BOTH HasSend and HasWait([lv])
	ev1 := fn.Events[1]
	if !ev1.HasSend || ev1.SendVar != "tr" || !ev1.HasWait || !reflect.DeepEqual(ev1.Awaited, []string{"lv"}) {
		t.Errorf("event 1 mismatch: %+v", ev1)
	}
	// Event 2: join before return -> waits ONLY on tr
	ev2 := fn.Events[2]
	if !ev2.HasWait || !ev2.IsJoin || !reflect.DeepEqual(ev2.Awaited, []string{"tr"}) {
		t.Errorf("event 2 mismatch: %+v", ev2)
	}
}
