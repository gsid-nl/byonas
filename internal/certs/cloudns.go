package certs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ClouDNS are the API credentials of a ClouDNS account: the main account
// (auth-id) or, better, an API sub-user limited to the zone (sub-auth-id).
type ClouDNS struct {
	AuthID    string `json:"auth_id,omitempty"`
	SubAuthID string `json:"sub_auth_id,omitempty"`
	Password  string `json:"password,omitempty"`
}

// dns puts the TXT record of a DNS-01 challenge in place and takes it away.
type dns interface {
	// present adds a TXT record for fqdn and waits until the provider's
	// name servers all serve it; the returned func removes it again.
	present(ctx context.Context, fqdn, value string, log func(string, ...any)) (func(), error)
}

type cloudns struct {
	creds ClouDNS
	base  string
	http  *http.Client
	poll  time.Duration
}

func newClouDNS(c ClouDNS) *cloudns {
	return &cloudns{creds: c, base: "https://api.cloudns.net/", http: &http.Client{Timeout: 30 * time.Second}, poll: 5 * time.Second}
}

// call posts to the API, credentials in the body rather than the URL, and
// decodes the answer into v. An answer with status Failed is an error.
func (c *cloudns) call(ctx context.Context, path string, params url.Values, v any) error {
	form := url.Values{"auth-password": {c.creds.Password}}
	if c.creds.SubAuthID != "" {
		form.Set("sub-auth-id", c.creds.SubAuthID)
	} else {
		form.Set("auth-id", c.creds.AuthID)
	}
	for k, vs := range params {
		form[k] = vs
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("ClouDNS: %v", err)
	}
	defer resp.Body.Close()
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return fmt.Errorf("ClouDNS answered %s without JSON", resp.Status)
	}
	var st struct {
		Status      string `json:"status"`
		Description string `json:"statusDescription"`
	}
	if json.Unmarshal(raw, &st) == nil && st.Status == "Failed" {
		return fmt.Errorf("ClouDNS: %s", st.Description)
	}
	if v != nil {
		return json.Unmarshal(raw, v)
	}
	return nil
}

// zone finds the zone of fqdn in the account: the longest suffix that is
// one, without its first skip labels.
func (c *cloudns) zone(ctx context.Context, fqdn string, skip int) (string, error) {
	labels := strings.Split(fqdn, ".")
	var last error
	for i := skip; i < len(labels)-1; i++ {
		z := strings.Join(labels[i:], ".")
		var info struct {
			Name string `json:"name"`
		}
		err := c.call(ctx, "dns/get-zone-info.json", url.Values{"domain-name": {z}}, &info)
		if err == nil && info.Name != "" {
			return z, nil
		}
		if err != nil {
			last = err
		}
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "auth") {
			return "", err // wrong credentials: no use trying more
		}
	}
	if last != nil {
		return "", fmt.Errorf("no zone in this ClouDNS account holds %s (%v)", fqdn, last)
	}
	return "", fmt.Errorf("no zone in this ClouDNS account holds %s", fqdn)
}

func (c *cloudns) present(ctx context.Context, fqdn, value string, log func(string, ...any)) (func(), error) {
	zone, err := c.zone(ctx, fqdn, 1)
	if err != nil {
		return nil, err
	}
	host := strings.TrimSuffix(fqdn, "."+zone)
	var added struct {
		Data struct {
			ID json.Number `json:"id"`
		} `json:"data"`
	}
	err = c.call(ctx, "dns/add-record.json", url.Values{"domain-name": {zone}, "record-type": {"TXT"}, "host": {host},
		"record": {value}, "ttl": {"60"}}, &added)
	if err != nil {
		return nil, err
	}
	log("TXT record %s added in zone %s", host, zone)
	remove := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := c.call(ctx, "dns/delete-record.json", url.Values{"domain-name": {zone}, "record-id": {added.Data.ID.String()}}, nil); err != nil {
			log("removing the TXT record failed: %v", err)
			return
		}
		log("TXT record removed")
	}
	// Wait until every ClouDNS name server has the record.
	deadline := time.Now().Add(3 * time.Minute)
	for {
		var updated bool
		if err := c.call(ctx, "dns/is-updated.json", url.Values{"domain-name": {zone}}, &updated); err == nil && updated {
			log("all ClouDNS name servers serve it")
			return remove, nil
		}
		if time.Now().After(deadline) {
			remove()
			return nil, fmt.Errorf("the ClouDNS name servers did not all serve the TXT record within 3 minutes")
		}
		select {
		case <-ctx.Done():
			remove()
			return nil, ctx.Err()
		case <-time.After(c.poll):
		}
	}
}
