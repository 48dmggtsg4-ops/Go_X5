package pool

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleWorkerUnbufferedQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	orders := []Order{{ID: 1}, {ID: 2}, {ID: 3}}
	var processed []int
	results, err := Run(ctx, orders, 1, 0, func(ctx context.Context, order Order) error {
		processed = append(processed, order.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != len(orders) || len(processed) != len(orders) {
		t.Fatalf("результатов %d, обработано %d, нужно %d", len(results), len(processed), len(orders))
	}
	for i, order := range orders {
		if processed[i] != order.ID || results[i].ID != order.ID || results[i].Err != nil {
			t.Errorf("заказ %d: обработан %d, результат %+v", order.ID, processed[i], results[i])
		}
	}
}

func TestDuplicateIDs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	orders := []Order{{ID: 1}, {ID: 2}, {ID: 1}, {ID: 1}}
	results, err := Run(ctx, orders, 3, 2, func(ctx context.Context, order Order) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[int]int{}
	for _, result := range results {
		counts[result.ID]++
		if result.Err != nil {
			t.Errorf("неожиданная ошибка: %+v", result)
		}
	}
	if len(results) != 4 || counts[1] != 3 || counts[2] != 1 {
		t.Errorf("неверное число результатов: %v", counts)
	}
}

func TestOrderErrorDoesNotStopPool(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	wantErr := errors.New("заказ отклонён")
	orders := []Order{{ID: 1}, {ID: 2}, {ID: 3}}
	results, err := Run(ctx, orders, 2, 1, func(ctx context.Context, order Order) error {
		if order.ID == 2 {
			return wantErr
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ошибка заказа отменила весь пул: %v", err)
	}
	want := map[int]error{1: nil, 2: wantErr, 3: nil}
	for _, result := range results {
		err, ok := want[result.ID]
		if !ok || !errors.Is(result.Err, err) {
			t.Errorf("неожиданный результат: %+v", result)
		}
		delete(want, result.ID)
	}
	if len(want) != 0 {
		t.Errorf("нет результатов: %v", want)
	}
}

func TestWorkerLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	entered := make(chan struct{}, 9)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	var active atomic.Int32
	orders := make([]Order, 9)
	for i := range orders {
		orders[i].ID = i + 1
	}
	done := make(chan struct{})
	var results []Result
	var runErr error
	go func() {
		defer close(done)
		results, runErr = Run(ctx, orders, 3, 2, func(ctx context.Context, order Order) error {
			current := active.Add(1)
			defer active.Add(-1)
			if current > 3 {
				t.Errorf("одновременно работают %d обработчиков, лимит 3", current)
			}
			entered <- struct{}{}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
				return nil
			}
		})
	}()

	for i := 0; i < 3; i++ {
		awaitSignal(t, entered)
	}
	free()
	awaitSignal(t, done)
	if runErr != nil || len(results) != len(orders) {
		t.Fatalf("результатов %d, ошибка %v", len(results), runErr)
	}
	if got := active.Load(); got != 0 {
		t.Errorf("после Run продолжают работать %d обработчиков", got)
	}
}

func TestCancelDuringProcessing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{}, 2)
	exited := make(chan struct{}, 2)
	orders := make([]Order, 20)
	for i := range orders {
		orders[i].ID = i + 1
	}
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		_, runErr = Run(ctx, orders, 2, 2, func(ctx context.Context, order Order) error {
			entered <- struct{}{}
			defer func() { exited <- struct{}{} }()
			<-ctx.Done()
			return ctx.Err()
		})
	}()

	awaitSignal(t, entered)
	awaitSignal(t, entered)
	cancel()
	awaitSignal(t, done)
	if !errors.Is(runErr, context.Canceled) {
		t.Errorf("ошибка = %v, нужна context.Canceled", runErr)
	}
	// Run уже вернулся: оба начатых обработчика должны были выйти.
	for i := 0; i < 2; i++ {
		select {
		case <-exited:
		default:
			t.Fatal("Run вернулся раньше обработчиков")
		}
	}
	select {
	case <-entered:
		t.Error("после отмены начался новый заказ")
	default:
	}
}

func TestAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results, err := Run(ctx, []Order{{ID: 1}}, 2, 1, func(ctx context.Context, order Order) error {
		t.Error("обработчик не должен запускаться")
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(results) != 0 {
		t.Errorf("результаты = %v, ошибка = %v", results, err)
	}
}

func TestEmptyInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	results, err := Run(ctx, nil, 2, 1, func(ctx context.Context, order Order) error {
		t.Error("для пустого входа не должно быть обработки")
		return nil
	})
	if err != nil || len(results) != 0 {
		t.Errorf("результаты = %v, ошибка = %v", results, err)
	}
}

func TestInvalidConfig(t *testing.T) {
	process := func(ctx context.Context, order Order) error { return nil }
	tests := []struct {
		name      string
		workers   int
		queueSize int
		process   func(context.Context, Order) error
	}{
		{name: "zero workers", workers: 0, queueSize: 1, process: process},
		{name: "negative workers", workers: -1, queueSize: 1, process: process},
		{name: "negative queue", workers: 1, queueSize: -1, process: process},
		{name: "nil processor", workers: 1, queueSize: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Run(context.Background(), []Order{{ID: 1}}, tt.workers, tt.queueSize, tt.process)
			if err == nil {
				t.Fatal("ожидалась ошибка параметров")
			}
		})
	}
}

func awaitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("не дождались завершения работы или события")
	}
}
