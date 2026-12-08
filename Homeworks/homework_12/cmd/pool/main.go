package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"example.com/lesson13/orders/pool"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	orders := []pool.Order{{ID: 1}, {ID: 2}, {ID: 2}, {ID: -1}}
	results, err := pool.Run(ctx, orders, 2, 1, processOrder)
	for _, result := range results {
		if result.Err != nil {
			fmt.Printf("Заказ %d: %v\n", result.ID, result.Err)
			continue
		}
		fmt.Printf("Заказ %d обработан\n", result.ID)
	}
	fmt.Println("Получено результатов:", len(results))
	fmt.Println("Причина завершения:", err)
}

func processOrder(ctx context.Context, order pool.Order) error {
	if order.ID < 1 {
		return errors.New("ID заказа должен быть положительным")
	}

	timer := time.NewTimer(50 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
