package jar_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// Every masked field has a marker of its own, so that a failure names
// the field.
var (
	maskedInfo = jar.Info{
		JarID: "long-jar-1", Title: "MARKtitle", OwnerName: "MARKowner",
		OwnerIcon: "https://img.example/MARKicon", Amount: 12345, Goal: 500000, Currency: 980,
	}
	maskedSendInfo = jar.SendInfo{
		Name: "MARKname", Description: "MARKdescription", Avatar: "https://img.example/MARKavatar",
		JarAmount: 12345, JarGoal: 500000, JarStatus: "ACTIVE", IsTrusted: true, LongJarID: "long-jar-1",
	}
)

// slogTime drops the timestamp, so that a record can be compared whole.
var slogTime = &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}}

func TestJarTypesMaskedView(t *testing.T) {
	type views struct{ fmt, text, json string }
	info, sendInfo := maskedInfo, maskedSendInfo
	infoViews := views{
		"{jarId:long-jar-1 currency:UAH amount:123.45 UAH goal:5000.00 UAH " +
			"closed:false closedSet:false titleSet:true descriptionSet:false ownerNameSet:true ownerIconSet:true}",
		`v.jarId=long-jar-1 v.currency=UAH v.amount="123.45 UAH" v.goal="5000.00 UAH" ` +
			`v.closed=false v.closedSet=false v.titleSet=true v.descriptionSet=false v.ownerNameSet=true v.ownerIconSet=true`,
		`{"jarId":"long-jar-1","currency":"UAH","amount":"123.45 UAH","goal":"5000.00 UAH",
		  "closed":false,"closedSet":false,"titleSet":true,"descriptionSet":false,"ownerNameSet":true,"ownerIconSet":true}`,
	}
	sendViews := views{
		"{longJarId:long-jar-1 currency:0 jarAmount:12345 jarAmountSet:false jarGoal:500000 jarStatus:ACTIVE isTrusted:true " +
			"nameSet:true ownerNameSet:false descriptionSet:true avatarSet:true}",
		`v.longJarId=long-jar-1 v.currency=0 v.jarAmount=12345 v.jarAmountSet=false v.jarGoal=500000 v.jarStatus=ACTIVE v.isTrusted=true ` +
			`v.nameSet=true v.ownerNameSet=false v.descriptionSet=true v.avatarSet=true`,
		`{"longJarId":"long-jar-1","currency":"0","jarAmount":12345,"jarAmountSet":false,"jarGoal":500000,"jarStatus":"ACTIVE","isTrusted":true,
		  "nameSet":true,"ownerNameSet":false,"descriptionSet":true,"avatarSet":true}`,
	}
	for _, tc := range []struct {
		name string
		v    any
		want views
	}{
		{"Info", info, infoViews},
		{"Info pointer", &info, infoViews},
		{"SendInfo", sendInfo, sendViews},
		{"SendInfo pointer", &sendInfo, sendViews},
		{"empty Info", jar.Info{Currency: 980}, views{
			"{jarId: currency:UAH amount:0.00 UAH goal:0.00 UAH closed:false closedSet:false titleSet:false descriptionSet:false ownerNameSet:false ownerIconSet:false}",
			`v.jarId="" v.currency=UAH v.amount="0.00 UAH" v.goal="0.00 UAH" ` +
				`v.closed=false v.closedSet=false v.titleSet=false v.descriptionSet=false v.ownerNameSet=false v.ownerIconSet=false`,
			`{"jarId":"","currency":"UAH","amount":"0.00 UAH","goal":"0.00 UAH",
			  "closed":false,"closedSet":false,"titleSet":false,"descriptionSet":false,"ownerNameSet":false,"ownerIconSet":false}`,
		}},
		{"empty SendInfo", jar.SendInfo{}, views{
			"{longJarId: currency:0 jarAmount:0 jarAmountSet:false jarGoal:0 jarStatus: isTrusted:false " +
				"nameSet:false ownerNameSet:false descriptionSet:false avatarSet:false}",
			`v.longJarId="" v.currency=0 v.jarAmount=0 v.jarAmountSet=false v.jarGoal=0 v.jarStatus="" v.isTrusted=false ` +
				`v.nameSet=false v.ownerNameSet=false v.descriptionSet=false v.avatarSet=false`,
			`{"longJarId":"","currency":"0","jarAmount":0,"jarAmountSet":false,"jarGoal":0,"jarStatus":"","isTrusted":false,
			  "nameSet":false,"ownerNameSet":false,"descriptionSet":false,"avatarSet":false}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
				assert.Equal(t, tc.want.fmt, fmt.Sprintf(verb, tc.v), verb)
			}

			var buf bytes.Buffer
			slog.New(slog.NewTextHandler(&buf, slogTime)).Info("x", "v", tc.v)
			assert.Equal(t, "level=INFO msg=x "+tc.want.text+"\n", buf.String())

			buf.Reset()
			slog.New(slog.NewJSONHandler(&buf, slogTime)).Info("x", "v", tc.v)
			assert.JSONEq(t, `{"level":"INFO","msg":"x","v":`+tc.want.json+`}`, buf.String())
		})
	}
}

// The JSON handler is left out here: it encodes a value nested in
// another type by the JSON of that type, which is not masked.
func TestNestedJarTypesAreMasked(t *testing.T) {
	info, sendInfo := maskedInfo, maskedSendInfo
	for _, v := range []any{
		[]jar.Info{info}, []*jar.Info{&info}, []jar.SendInfo{sendInfo}, map[string]jar.SendInfo{"k": sendInfo},
		struct{ V jar.Info }{info}, struct{ V jar.SendInfo }{sendInfo}, &struct{ V jar.Info }{info},
		struct{ V any }{&info}, struct{ V any }{&sendInfo}, struct{ jar.Info }{info},
	} {
		out := ""
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			s := fmt.Sprintf(verb, v)
			assert.NotContains(t, s, "MARK", "%T %s", v, verb)
			out += s
		}
		var buf bytes.Buffer
		slog.New(slog.NewTextHandler(&buf, slogTime)).Info("x", "v", v)
		assert.NotContains(t, buf.String(), "MARK", "%T", v)
		assert.Contains(t, out, "long-jar-1", "%T", v)
	}
}

// JSON is the wire format: masking must not touch it.
func TestJarTypesJSONIsNotMasked(t *testing.T) {
	b, err := json.Marshal(maskedInfo)
	require.NoError(t, err)
	var info jar.Info
	require.NoError(t, json.Unmarshal(b, &info))
	assert.Equal(t, maskedInfo, info)

	b, err = json.Marshal(maskedSendInfo)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"name":"MARKname"`)
	assert.Contains(t, string(b), `"description":"MARKdescription"`)
}

// An answer that is an error and also has the fields of a jar keeps them
// out of the error text; they stay in Body.
func TestErrorTextOmitsJarFields(t *testing.T) {
	const fields = `"title":"MARKtitle","ownerName":"MARKowner","name":"MARKname","description":"MARKdescription"`
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"rate limited in a 200": {http.StatusOK, `{"errCode":"TMR","errText":"wait","jarId":"x",` + fields + `}`},
		"errCode is a number":   {http.StatusOK, `{"errCode":1,` + fields + `}`},
		"field of another type": {http.StatusOK, `{"amount":"MARKamount","jarAmount":"MARKamount",` + fields + `}`},
		"not found alias":       {http.StatusBadRequest, `{"errCode":"DEFAULT_ERROR","errText":"invalid alias",` + fields + `}`},
		"server error":          {http.StatusInternalServerError, `{` + fields + `}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
			require.NoError(t, err)
			_, longErr := c.ByLongID(context.Background(), "x")
			_, shortErr := c.ByShortID(context.Background(), "x")
			for _, err := range []error{longErr, shortErr} {
				require.Error(t, err)
				var buf bytes.Buffer
				slog.New(slog.NewJSONHandler(&buf, slogTime)).Info("x", "err", err)
				slog.New(slog.NewTextHandler(&buf, slogTime)).Info("x", "err", err)
				for _, verb := range []string{"%v", "%+v", "%s", "%q"} {
					fmt.Fprintf(&buf, verb+"\n", err)
				}
				assert.NotContains(t, buf.String(), "MARK")
			}
		})
	}
}
