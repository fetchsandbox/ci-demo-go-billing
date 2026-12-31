package billing

import (
	"encoding/json"
	"net/http"
)

type refundProvider interface {
	Refund(charge, key string) (string, error)
}

type ledger interface {
	Save(order, refund string) error
}

func handler(provider refundProvider, store ledger, broken bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /refund/{order}", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Charge string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Charge == "" {
			http.Error(w, "invalid charge", http.StatusBadRequest)
			return
		}
		order := r.PathValue("order")
		key := "refund:" + order
		if broken {
			key += ":" + r.Header.Get("X-Delivery")
		}
		id, err := provider.Refund(in.Charge, key)
		if err != nil || store.Save(order, id) != nil {
			http.Error(w, "refund unconfirmed", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
	})
	return mux
}
