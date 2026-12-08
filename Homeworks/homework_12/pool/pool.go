package pool

import (
	"context"
	"errors"
	"sync"
)

type Order struct {
	ID int
}

type Result struct {
	ID  int
	Err error
}

// Run обрабатывает заказы постоянным числом работников и ждёт все свои горутины.
// Ошибка отдельного заказа попадает в Result и не отменяет остальные заказы.
// При отмене часть результатов может быть потеряна; process должен учитывать ctx.
func Run(ctx context.Context, orders []Order, workers, queueSize int, process func(context.Context, Order) error) ([]Result, error) {
	if workers < 1 {
		return nil, errors.New("число работников должно быть положительным")
	}
	if queueSize < 0 {
		return nil, errors.New("ёмкость очереди не может быть отрицательной")
	}
	if process == nil {
		return nil, errors.New("не задан обработчик заказа")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	jobs := make(chan Order, queueSize)
	results := make(chan Result)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(jobs)

		for _, order := range orders {
			if ctx.Err() != nil {
				return
			}

			select {
			case <-ctx.Done():
				return
			case jobs <- order:
			}
		}
	}()

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for {
				select {
				case <-ctx.Done():
					return
				case order, ok := <-jobs:
					if !ok {
						return
					}
					if ctx.Err() != nil {
						return
					}

					result := Result{ID: order.ID, Err: process(ctx, order)}
					select {
					case <-ctx.Done():
						return
					case results <- result:
					}
				}
			}
		}()
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	var collected []Result
	for result := range results {
		collected = append(collected, result)
	}
	return collected, ctx.Err()
}
