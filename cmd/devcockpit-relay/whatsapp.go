package main

import (
	"io"
	"net/http"
)

// Phase 6 placeholder: WhatsApp Cloud API webhook verification & incoming envelope endpoint.
func whatsappWebhookHandler(verifyToken string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			mode := r.URL.Query().Get("hub.mode")
			token := r.URL.Query().Get("hub.verify_token")
			challenge := r.URL.Query().Get("hub.challenge")
			if mode == "subscribe" && verifyToken != "" && token == verifyToken {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(challenge))
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			_, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20))
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"whatsapp_phase6_planned"}`))
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
