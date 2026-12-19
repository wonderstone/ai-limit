package credits

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
)

func mac(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func canonical(method, host, query string, headers map[string]string) (string, string) {
	names := []string{"host"}
	for k := range headers {
		names = append(names, k)
	}
	slices.Sort(names)
	var fields strings.Builder
	for _, k := range names {
		v := headers[k]
		if k == "host" {
			v = host
		}
		fields.WriteString(k + ":" + strings.TrimSpace(v) + "\n")
	}
	signed := strings.Join(names, ";")
	return strings.Join([]string{method, "/", query, fields.String(), signed, digest("")}, "\n"), signed
}

func arkRequest(ak, sk, region string, t time.Time) request {
	const host = "open.volcengineapi.com"
	const query = "Action=QueryBalanceAcct&Version=2022-01-01"
	stamp := t.UTC().Format("20060102T150405Z")
	h := map[string]string{"x-date": stamp, "x-content-sha256": digest("")}
	raw, signed := canonical("GET", host, query, h)
	parts := []string{stamp[:8], region, "billing", "request"}
	scope := strings.Join(parts, "/")
	strToSign := strings.Join([]string{"HMAC-SHA256", stamp, scope, digest(raw)}, "\n")
	key := []byte(sk)
	for _, part := range parts {
		key = mac(key, part)
	}
	h["Authorization"] = fmt.Sprintf("HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%x", ak, scope, signed, mac(key, strToSign))
	return request{method: "GET", endpoint: "https://" + host + "/?" + query, headers: h}
}

// Alibaba Cloud BSS OpenAPI 2017-12-14 QueryAccountBalance, ACS3 signature.
// Keep the action, method, region routing and empty body of the SDK request.
func alibabaRequest(ak, sk, region, nonce string, t time.Time) request {
	host := "business.aliyuncs.com"
	if !strings.HasPrefix(region, "cn-") {
		host = "business.ap-southeast-1.aliyuncs.com"
	}
	h := map[string]string{
		"x-acs-action":          "QueryAccountBalance",
		"x-acs-version":         "2017-12-14",
		"x-acs-date":            iso(t),
		"x-acs-signature-nonce": nonce,
		"x-acs-content-sha256":  digest(""),
	}
	raw, signed := canonical("POST", host, "", h)
	const algorithm = "ACS3-HMAC-SHA256"
	sig := mac([]byte(sk), algorithm+"\n"+digest(raw))
	h["Authorization"] = fmt.Sprintf("%s Credential=%s,SignedHeaders=%s,Signature=%x", algorithm, ak, signed, sig)
	h["Accept"] = "application/json"
	return request{method: "POST", endpoint: "https://" + host + "/", headers: h}
}

func (c *Client) cloudBalance(ctx context.Context, r Data, id string, env map[string]string, ak, sk string) {
	var q request
	var region string
	if id == "ark" {
		_, region = lookup(env, "VOLCENGINE_REGION", "ARK_REGION")
		if region == "" {
			region = "cn-beijing"
		}
		q = arkRequest(ak, sk, region, c.now())
	} else {
		_, region = lookup(env, "ALIBABA_CLOUD_REGION_ID", "ALICLOUD_REGION_ID", "DASHSCOPE_REGION")
		if region == "" {
			region = "cn-hangzhou"
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		q = alibabaRequest(ak, sk, region, hex.EncodeToString(nonce[:]), c.now())
	}
	d, status, code := c.json(ctx, q)
	if code != "" {
		failed(r, status)
		r["breakdown"] = Data{"region": region}
		if code == "billing_access_denied" {
			r["message"] = "Balance API access denied: missing billing:QueryBalanceAcct permission"
		}
		return
	}
	if id == "ark" {
		x := obj(d["Result"])
		if x == nil {
			failed(r, status)
			return
		}
		r["amount"] = number(x["AvailableBalance"])
		r["breakdown"] = Data{
			"cash_balance":    number(x["CashBalance"]),
			"credit_limit":    number(x["CreditLimit"]),
			"freeze_amount":   number(x["FreezeAmount"]),
			"arrears_balance": number(x["ArrearsBalance"]),
			"region":          region,
		}
		return
	}
	if body := obj(d["body"]); body != nil {
		d = body
	}
	x := obj(d["Data"])
	if d["Success"] == false || x == nil {
		failed(r, status)
		r["breakdown"] = Data{"region": region}
		return
	}
	cur := strings.ToUpper(str(x["Currency"]))
	if cur == "" {
		cur = "CNY"
	}
	r["amount"] = number(x["AvailableAmount"])
	r["currency"] = cur
	r["threshold"] = map[string]any{"USD": 5.0, "CNY": 50.0}[cur]
	r["breakdown"] = Data{
		"available_cash_amount": number(x["AvailableCashAmount"]),
		"credit_amount":         number(x["CreditAmount"]),
		"quota_limit":           number(x["QuotaLimit"]),
		"region":                region,
		"request_id":            d["RequestId"],
	}
}
