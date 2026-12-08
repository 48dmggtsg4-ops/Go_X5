package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/lesson13/orders/server"
)

func main() {
	if err := run(); err != nil {
		log.Println("Ошибка сервера:", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", "127.0.0.1:8080", "адрес HTTP-сервера")
	shutdownTimeout := flag.Duration("shutdown-timeout", 3*time.Second, "срок завершения активных запросов")
	requestDelay := flag.Duration("request-delay", 2*time.Second, "время обработки заказа")
	flag.Parse()

	if *shutdownTimeout <= 0 {
		return errors.New("срок завершения должен быть положительным")
	}
	if *requestDelay < 0 {
		return errors.New("задержка не может быть отрицательной")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/slow", func(w http.ResponseWriter, r *http.Request) {
		log.Println("Начата обработка заказа")
		timer := time.NewTimer(*requestDelay)
		defer timer.Stop()

		select {
		case <-r.Context().Done():
			log.Println("Обработка заказа отменена:", r.Context().Err())
			return
		case <-timer.C:
		}

		if _, err := io.WriteString(w, "order ready\n"); err != nil {
			log.Println("Ошибка отправки ответа:", err)
			return
		}
		log.Println("Заказ обработан")
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("открытие порта: %w", err)
	}
	defer listener.Close()

	log.Println("Сервер слушает", listener.Addr())
	err = server.Run(ctx, srv, listener, *shutdownTimeout)
	if err != nil {
		return err
	}
	log.Println("Сервер завершён, активные запросы закончились")
	return nil
}
