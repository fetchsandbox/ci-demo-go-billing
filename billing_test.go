package billing

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type twin struct {
	base, key string
	http      *http.Client
}

func (s twin) call(method, path, idempotency string, form url.Values, result any) error {
	req, err := http.NewRequest(method, s.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if idempotency != "" {
		req.Header.Set("Idempotency-Key", idempotency)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unexpected twin HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(result)
}

func (s twin) Refund(charge, idempotency string) (string, error) {
	var response struct{ ID string }
	err := s.call("POST", "/v1/refunds", idempotency, url.Values{"charge": {charge}, "amount": {"100"}}, &response)
	return response.ID, err
}

type postgres struct{ dsn string }

func (p postgres) command(sql string, vars ...string) error {
	args := []string{"-X", "-q", "-w", "-v", "ON_ERROR_STOP=1"}
	for _, v := range vars {
		args = append(args, "-v", v)
	}
	endpoint, err := url.Parse(p.dsn)
	if err != nil || endpoint.User == nil || endpoint.Hostname() == "" || len(endpoint.Path) < 2 {
		return errors.New("could not parse the disposable PostgreSQL URL")
	}
	password, _ := endpoint.User.Password()
	cmd := exec.Command("psql", args...)
	cmd.Env = append(os.Environ(), "PGHOST="+endpoint.Hostname(), "PGPORT="+endpoint.Port(),
		"PGUSER="+endpoint.User.Username(), "PGPASSWORD="+password, "PGDATABASE="+endpoint.Path[1:])
	cmd.Stdin = strings.NewReader(sql)
	return cmd.Run()
}

func (p postgres) Save(order, refund string) error {
	return p.command("INSERT INTO refund_ledger VALUES (:'order_id', :'refund_id') ON CONFLICT DO NOTHING;\n",
		"order_id="+order, "refund_id="+refund)
}

func TestSameOrderTwoDeliveries(t *testing.T) {
	s := twin{base: strings.TrimSuffix(os.Getenv("STRIPE_API_BASE"), "/"), key: os.Getenv("STRIPE_API_KEY"),
		http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}}
	db := postgres{os.Getenv("DATABASE_URL")}
	if s.base == "" || s.key == "" || db.dsn == "" {
		t.Fatal("configure the disposable Stripe twin and PostgreSQL database")
	}
	if err := db.command("CREATE TABLE refund_ledger(order_id text PRIMARY KEY, refund_id text NOT NULL); CREATE TABLE provider_check(refunds integer NOT NULL);"); err != nil {
		t.Fatal("could not initialize fixture state")
	}
	var payment struct{ ID string }
	form := url.Values{"amount": {"1200"}, "currency": {"usd"}, "payment_method": {"pm_card_visa"}}
	if err := s.call("POST", "/v1/payment_intents", "", form, &payment); err != nil {
		t.Fatal(err)
	}
	var confirmed struct {
		Charge string `json:"latest_charge"`
	}
	if err := s.call("POST", "/v1/payment_intents/"+payment.ID+"/confirm", "",
		url.Values{"payment_method": {"pm_card_visa"}}, &confirmed); err != nil || confirmed.Charge == "" {
		t.Fatal("payment confirmation did not return a charge")
	}
	server := httptest.NewServer(handler(s, db, os.Getenv("FS_DEMO_BROKEN") == "1"))
	defer server.Close()
	var ids []string
	for _, delivery := range []string{"first", "retry"} {
		request, _ := http.NewRequest("POST", server.URL+"/refund/demo-order",
			strings.NewReader(fmt.Sprintf(`{"Charge":%q}`, confirmed.Charge)))
		request.Header.Set("X-Delivery", delivery)
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var result struct{ ID string }
		err = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result)
		response.Body.Close()
		if err != nil || response.StatusCode != 200 || result.ID == "" {
			t.Fatal("refund route did not return an accepted refund")
		}
		ids = append(ids, result.ID)
	}
	var refunds struct{ Data []json.RawMessage }
	if err := s.call("GET", "/v1/refunds?charge="+url.QueryEscape(confirmed.Charge), "", nil, &refunds); err != nil {
		t.Fatal(err)
	}
	if err := db.command("INSERT INTO provider_check VALUES (:'count');\n", fmt.Sprintf("count=%d", len(refunds.Data))); err != nil {
		t.Fatal("could not persist provider read-back")
	}
	if ids[0] != ids[1] || len(refunds.Data) != 1 {
		t.Fatal("the second request must reuse the original twin refund")
	}
}
