package business_test

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

// The expected values below are from the published corp-api spec
// (corp.yaml, schemas as printed there):
//
//	BatchEmployee.identification        string, minLength 1, maxLength 50
//	BatchEmployee.attributes            array, minItems 1
//	BatchAttribute.attributeName        string, minLength 1
//	BatchAttribute.sortOrder            integer, minimum 0
//	DeletePayslipsRequest.identifications  array of string, minItems 1
//	period                              string, format YearMonth, "YYYY-MM"
//
// The items of identifications have no limit of their own, BatchAttribute.value
// has no minLength, and sortOrder has no maximum. BatchPayslipRequest.employees
// (1..1000) is covered in salary_limits_test.go.

// requireRefused checks that err is the sentinel and not an API error, and that
// nothing reached the fake server.
func requireRefused(t *testing.T, err error, rec *recorder) {
	t.Helper()
	require.ErrorIs(t, err, business.ErrInvalidRequest)
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr)
	assert.Empty(t, rec.sent(), "a refused request is not sent")
}

func uploadRefusal(t *testing.T, in business.BatchPayslipRequest) error {
	t.Helper()
	c, rec := newRecorder(t)
	_, err := c.UploadPayslips(t.Context(), &in)
	requireRefused(t, err, rec)

	return err
}

func assertUploadRefused(t *testing.T, in business.BatchPayslipRequest, wantIn string) {
	t.Helper()
	err := uploadRefusal(t, in)
	assert.Contains(t, err.Error(), wantIn)
}

func assertUploadSent(t *testing.T, in business.BatchPayslipRequest) {
	t.Helper()
	c, rec := newRecorder(t)
	want, err := json.Marshal(in)
	require.NoError(t, err)
	_, err = c.UploadPayslips(t.Context(), &in)
	require.NoError(t, err)
	sent := rec.sent()
	require.Len(t, sent, 1)
	assert.JSONEq(t, string(want), string(sent[0]))
}

func deleteRefusal(t *testing.T, in business.DeletePayslipsRequest) error {
	t.Helper()
	c, rec := newRecorder(t)
	err := c.DeletePayslips(t.Context(), &in)
	requireRefused(t, err, rec)

	return err
}

func assertDeleteSent(t *testing.T, in business.DeletePayslipsRequest) {
	t.Helper()
	c, rec := newRecorder(t)
	want, err := json.Marshal(in)
	require.NoError(t, err)
	require.NoError(t, c.DeletePayslips(t.Context(), &in))
	sent := rec.sent()
	require.Len(t, sent, 1)
	assert.JSONEq(t, string(want), string(sent[0]))
}

// oneEmployee is a request with a single employee, which the test then
// changes. Its first attribute is valid.
func oneEmployee(identification string) business.BatchPayslipRequest {
	in := payslipRequest(1)
	in.Employees[0].Identification = identification

	return in
}

func TestBatchEmployeeIdentification_limits(t *testing.T) {
	// 26 and 50 Cyrillic letters are 52 and 100 bytes: the limit is in
	// characters, as minLength and maxLength are.
	cyr := func(n int) string { return strings.Repeat("ж", n) }
	// Outside the Basic Multilingual Plane a character is one code point, four
	// bytes and two UTF-16 units; JSON Schema counts code points.
	emoji := func(n int) string { return strings.Repeat("😀", n) }

	refused := map[string]string{
		"empty":         "",
		"51 ascii":      strings.Repeat("1", 51),
		"51 cyrillic":   cyr(51),
		"100 ascii":     strings.Repeat("1", 100),
		"51 emoji":      emoji(51),
		"51 bad bytes":  strings.Repeat("\xff", 51),
		"1000 cyrillic": cyr(1000),
	}
	for name, id := range refused {
		t.Run("refused "+name, func(t *testing.T) {
			assertUploadRefused(t, oneEmployee(id), "employee 1: identification must be 1 to 50 characters")
		})
	}
	t.Run("refused 50 bad bytes", func(t *testing.T) {
		assertUploadRefused(t, oneEmployee(strings.Repeat("\xff", 50)), "employees[0].identification is not valid UTF-8")
	})
	t.Run("refused blank", func(t *testing.T) {
		assertUploadRefused(t, oneEmployee(" "), "employee 1: identification is empty or blank")
	})
	sent := map[string]string{
		"1 ascii":     "1",
		"1 cyrillic":  "ж",
		"1 emoji":     "😀",
		"2 ascii":     "12",
		"49 ascii":    strings.Repeat("1", 49),
		"50 ascii":    strings.Repeat("1", 50),
		"26 cyrillic": cyr(26),
		"49 cyrillic": cyr(49),
		"50 cyrillic": cyr(50),
		"50 emoji":    emoji(50),
	}
	for name, id := range sent {
		t.Run("sent "+name, func(t *testing.T) {
			assertUploadSent(t, oneEmployee(id))
		})
	}
}

func TestBatchEmployeeAttributes_minItems(t *testing.T) {
	for name, attrs := range map[string]business.BatchAttributes{
		"nil":   nil,
		"empty": {},
	} {
		t.Run("refused "+name, func(t *testing.T) {
			in := payslipRequest(1)
			in.Employees[0].Attributes = attrs
			assertUploadRefused(t, in, "employee 1: attributes must not be empty")
		})
	}
	t.Run("sent 1", func(t *testing.T) {
		assertUploadSent(t, payslipRequest(1))
	})
	t.Run("sent 2", func(t *testing.T) {
		in := payslipRequest(1)
		in.Employees[0].Attributes = append(in.Employees[0].Attributes,
			business.BatchAttribute{AttributeName: "Премія", Value: "10000", SortOrder: 2})
		assertUploadSent(t, in)
	})
}

func TestBatchAttributeName_minLength(t *testing.T) {
	t.Run("refused empty", func(t *testing.T) {
		in := payslipRequest(1)
		in.Employees[0].Attributes[0].AttributeName = ""
		assertUploadRefused(t, in, "employee 1, attribute 1: attributeName must not be empty")
	})
	// minLength 1 only: a blank name is a name, and a value may be empty.
	for name, attr := range map[string]business.BatchAttribute{
		"one letter":     {AttributeName: "x", Value: "1"},
		"one cyrillic":   {AttributeName: "ж", Value: "1"},
		"blank name":     {AttributeName: " ", Value: "1"},
		"empty value":    {AttributeName: "Премія", Value: ""},
		"suffix":         {AttributeName: "Премія", Value: "1", AttributeSuffix: "грн"},
		"very long name": {AttributeName: strings.Repeat("ж", 5000), Value: "1"},
	} {
		t.Run("sent "+name, func(t *testing.T) {
			in := payslipRequest(1)
			in.Employees[0].Attributes[0] = attr
			assertUploadSent(t, in)
		})
	}
}

func TestBatchAttributeSortOrder_minimum(t *testing.T) {
	for _, order := range []int{math.MinInt, -1000, -2, -1} {
		t.Run("refused "+strconv.Itoa(order), func(t *testing.T) {
			in := payslipRequest(1)
			in.Employees[0].Attributes[0].SortOrder = order
			assertUploadRefused(t, in, "employee 1, attribute 1: sortOrder must not be negative")
		})
	}
	// The spec sets no maximum.
	for _, order := range []int{0, 1, 2, 1000, math.MaxInt} {
		t.Run("sent "+strconv.Itoa(order), func(t *testing.T) {
			in := payslipRequest(1)
			in.Employees[0].Attributes[0].SortOrder = order
			assertUploadSent(t, in)
		})
	}
}

// The error says which employee and which attribute, counting from 1, and a bad
// row anywhere in the batch stops the whole request.
func TestPayslipUpload_namesTheRow(t *testing.T) {
	breakers := []struct {
		name string
		do   func(e *business.BatchEmployee, attr int)
		want func(employee, attr int) string
	}{
		{"identification", func(e *business.BatchEmployee, _ int) { e.Identification = "" },
			func(employee, _ int) string {
				return fmt.Sprintf("employee %d: identification must be", employee)
			}},
		{"attributes", func(e *business.BatchEmployee, _ int) { e.Attributes = nil },
			func(employee, _ int) string {
				return fmt.Sprintf("employee %d: attributes must not be empty", employee)
			}},
		{"attributeName", func(e *business.BatchEmployee, attr int) { e.Attributes[attr-1].AttributeName = "" },
			func(employee, attr int) string {
				return fmt.Sprintf("employee %d, attribute %d: attributeName must not be empty", employee, attr)
			}},
		{"sortOrder", func(e *business.BatchEmployee, attr int) { e.Attributes[attr-1].SortOrder = -1 },
			func(employee, attr int) string {
				return fmt.Sprintf("employee %d, attribute %d: sortOrder must not be negative", employee, attr)
			}},
	}
	for _, b := range breakers {
		t.Run(b.name, func(t *testing.T) {
			for _, row := range [][2]int{{1, 1}, {1, 3}, {2, 2}, {3, 1}, {500, 3}, {1000, 3}} {
				employee, attr := row[0], row[1]
				t.Run(fmt.Sprintf("employee %d attribute %d", employee, attr), func(t *testing.T) {
					in := payslipRequest(1000)
					for i := range in.Employees {
						in.Employees[i].Attributes = business.BatchAttributes{
							{AttributeName: "a", Value: "1", SortOrder: 0},
							{AttributeName: "b", Value: "2", SortOrder: 1},
							{AttributeName: "c", Value: "3", SortOrder: 2},
						}
					}
					b.do(&in.Employees[employee-1], attr)
					assertUploadRefused(t, in, b.want(employee, attr))
				})
			}
		})
	}
}

// The first bad row in the order of the request is the one named: employees
// in order, and for each employee its identification, then its attributes,
// then each attribute's name, then its sortOrder.
func TestPayslipUpload_firstBadRowIsNamed(t *testing.T) {
	good := func() business.BatchEmployee { return payslipRequest(1).Employees[0] }
	bad := func(mutate func(e *business.BatchEmployee)) business.BatchEmployee {
		e := good()
		mutate(&e)

		return e
	}
	badID := func(e *business.BatchEmployee) { e.Identification = "" }
	noAttrs := func(e *business.BatchEmployee) { e.Attributes = nil }
	badName := func(e *business.BatchEmployee) { e.Attributes[0].AttributeName = "" }
	badOrder := func(e *business.BatchEmployee) { e.Attributes[0].SortOrder = -1 }

	t.Run("an earlier employee wins over a later one", func(t *testing.T) {
		in := business.BatchPayslipRequest{Period: "2026-01", Employees: business.BatchEmployees{
			good(), bad(badOrder), bad(badID),
		}}
		assertUploadRefused(t, in, "employee 2, attribute 1: sortOrder")
	})
	t.Run("identification wins over attributes of the same employee", func(t *testing.T) {
		e := bad(badID)
		e.Attributes = nil
		in := business.BatchPayslipRequest{Period: "2026-01", Employees: business.BatchEmployees{good(), e}}
		assertUploadRefused(t, in, "employee 2: identification")
	})
	t.Run("an earlier attribute wins over a later one", func(t *testing.T) {
		e := good()
		e.Attributes = business.BatchAttributes{
			{AttributeName: "a", Value: "1", SortOrder: 0},
			{AttributeName: "b", Value: "2", SortOrder: -1},
			{AttributeName: "", Value: "3", SortOrder: 2},
		}
		in := business.BatchPayslipRequest{Period: "2026-01", Employees: business.BatchEmployees{e}}
		assertUploadRefused(t, in, "employee 1, attribute 2: sortOrder")
	})
	t.Run("name wins over sortOrder of the same attribute", func(t *testing.T) {
		e := bad(badName)
		e.Attributes[0].SortOrder = -1
		in := business.BatchPayslipRequest{Period: "2026-01", Employees: business.BatchEmployees{e}}
		assertUploadRefused(t, in, "employee 1, attribute 1: attributeName")
	})
	t.Run("missing attributes name the employee, not an attribute", func(t *testing.T) {
		in := business.BatchPayslipRequest{Period: "2026-01", Employees: business.BatchEmployees{bad(noAttrs)}}
		err := uploadRefusal(t, in)
		assert.NotContains(t, err.Error(), "attribute 1")
	})
}

// The checks come after the nil request and the number of employees, and the
// period comes before the rows, as the fields do in the request.
func TestUploadPayslips_orderOfChecks(t *testing.T) {
	t.Run("nil request", func(t *testing.T) {
		c, rec := newRecorder(t)
		_, err := c.UploadPayslips(t.Context(), nil)
		require.ErrorIs(t, err, business.ErrNilRequest)
		assert.NotErrorIs(t, err, business.ErrInvalidRequest)
		assert.Empty(t, rec.sent())
	})
	t.Run("number of employees before the period and the rows", func(t *testing.T) {
		in := payslipRequest(1001)
		in.Period = "bad"
		in.Employees[0].Identification = ""
		assertUploadRefused(t, in, "employees must be 1 to 1000")

		in = business.BatchPayslipRequest{Period: "bad"}
		assertUploadRefused(t, in, "employees must be 1 to 1000")
	})
	t.Run("period before the rows", func(t *testing.T) {
		in := payslipRequest(2)
		in.Period = "2026-13"
		in.Employees[0].Identification = ""
		err := uploadRefusal(t, in)
		assert.Contains(t, err.Error(), "period must be YYYY-MM")
		assert.NotContains(t, err.Error(), "employee 1")
	})
	t.Run("delete: nil request", func(t *testing.T) {
		c, rec := newRecorder(t)
		err := c.DeletePayslips(t.Context(), nil)
		require.ErrorIs(t, err, business.ErrNilRequest)
		assert.NotErrorIs(t, err, business.ErrInvalidRequest)
		assert.Empty(t, rec.sent())
	})
	t.Run("delete: period before identifications", func(t *testing.T) {
		err := deleteRefusal(t, business.DeletePayslipsRequest{Period: "2026-13"})
		assert.Contains(t, err.Error(), "period must be YYYY-MM")
		assert.NotContains(t, err.Error(), "identifications")
	})
}

func TestDeletePayslips_identificationsMinItems(t *testing.T) {
	for name, ids := range map[string][]string{"nil": nil, "empty": {}} {
		t.Run("refused "+name, func(t *testing.T) {
			err := deleteRefusal(t, business.DeletePayslipsRequest{Period: "2026-01", Identifications: ids})
			assert.Contains(t, err.Error(), "identifications must not be empty")
		})
	}
	t.Run("sent 1", func(t *testing.T) {
		assertDeleteSent(t, business.DeletePayslipsRequest{Period: "2026-01", Identifications: []string{"3262002039"}})
	})
	t.Run("sent 2", func(t *testing.T) {
		assertDeleteSent(t, business.DeletePayslipsRequest{
			Period: "2026-01", Identifications: []string{"3262002039", "1234567890"},
		})
	})
	// The spec gives the items no limit of their own.
	t.Run("item length is not checked", func(t *testing.T) {
		assertDeleteSent(t, business.DeletePayslipsRequest{
			Period: "2026-01", Identifications: []string{strings.Repeat("1", 51), "ж"},
		})
	})
}

// The identification query parameter of the PDF call has no limit in the spec
// (the 1 to 50 is on the field of the batch), so its length is not checked.
func TestPayslipPDF_identificationLengthIsNotChecked(t *testing.T) {
	for name, id := range map[string]string{
		"51 characters": strings.Repeat("1", 51), "cyrillic": strings.Repeat("ж", 200),
	} {
		t.Run(name, func(t *testing.T) {
			c, rec := newRecorder(t)
			_, err := c.PayslipPDF(t.Context(), id, "2026-01")
			require.NoError(t, err)
			assert.Len(t, rec.sent(), 1)
		})
	}
}

// periodCalls are the calls that take a period of a payslip import.
func periodCalls() map[string]func(t *testing.T, c *business.Client, period string) error {
	return map[string]func(t *testing.T, c *business.Client, period string) error{
		"UploadPayslips": func(t *testing.T, c *business.Client, period string) error {
			in := payslipRequest(1)
			in.Period = period
			_, err := c.UploadPayslips(t.Context(), &in)

			return err
		},
		"DeletePayslips": func(t *testing.T, c *business.Client, period string) error {
			return c.DeletePayslips(t.Context(), &business.DeletePayslipsRequest{
				Period: period, Identifications: []string{"3262002039"},
			})
		},
		"ImportStatus": func(t *testing.T, c *business.Client, period string) error {
			_, err := c.ImportStatus(t.Context(), period)

			return err
		},
		"DeleteImport": func(t *testing.T, c *business.Client, period string) error {
			return c.DeleteImport(t.Context(), period)
		},
		"SendPayslipsToMobile": func(t *testing.T, c *business.Client, period string) error {
			_, err := c.SendPayslipsToMobile(t.Context(), period)

			return err
		},
		"PayslipPDF": func(t *testing.T, c *business.Client, period string) error {
			_, err := c.PayslipPDF(t.Context(), "3262002039", period)

			return err
		},
	}
}

func TestPayslipPeriod_format(t *testing.T) {
	refused := []string{
		"", "2026", "2026-", "-01", "2026-1", "2026-001", "2026-00", "2026-13", "2026-19", "2026-99",
		"26-01", "202-01", "2026-011", "202:-01", "202/-01", "20260-1", "20260-01", "202601", "2026/01", "2026.01", "2026_01", "2026 01",
		"2026-01-01", "2026-01-", "2026-1-1", " 2026-01", "2026-01 ", "2026-01\n", "\n2026-01", "2026-01\x00",
		"2026--1", "--2026-1", "-026-01", "+026-01", "abcd-ef", "2O26-01", "2026-O1", "2026-1a",
		"2026-0١",       // an Arabic-Indic digit is not an ASCII digit
		"２０２６-０１",       // nor is a fullwidth one
		"2026-01\u200b", // a zero-width space after the month
		"января 2026", "Jan 2026", "2026-Jan",
		strings.Repeat("2026-01", 100),
	}
	valid := []string{"2026-01", "2026-09", "2026-10", "2026-12", "1970-01", "0001-01", "9999-12", "2099-06"}

	for name, call := range periodCalls() {
		t.Run(name, func(t *testing.T) {
			for _, period := range refused {
				t.Run(fmt.Sprintf("refused %q", period), func(t *testing.T) {
					c, rec := newRecorder(t)
					err := call(t, c, period)
					requireRefused(t, err, rec)
					assert.Contains(t, err.Error(), "period must be YYYY-MM")
				})
			}
			for _, period := range valid {
				t.Run("sent "+period, func(t *testing.T) {
					c, rec := newRecorder(t)
					require.NoError(t, call(t, c, period))
					assert.Len(t, rec.sent(), 1)
				})
			}
		})
	}
}

// Every message names the field and a position, and none contains a value of
// the request: not an identification, a name, a value of an attribute, a suffix,
// the order, the period or the length.
func TestPayslipLimits_errorsHaveNoValue(t *testing.T) {
	const (
		secretID     = "SECRETID42"
		secretName   = "СЕКРЕТНАНАЗВА"
		secretValue  = "SECRETVALUE77"
		secretSuffix = "SECRETSUFFIX"
	)
	// Digits that appear in no message: the position numbers are 1 and 2.
	secrets := []string{secretID, secretName, secretValue, secretSuffix, "987654321", "ж", "😀", "2026-13", "6666"}

	rich := func() business.BatchPayslipRequest {
		return business.BatchPayslipRequest{Period: "2026-01", Employees: business.BatchEmployees{
			{Identification: secretID, Attributes: business.BatchAttributes{
				{AttributeName: secretName, Value: secretValue, SortOrder: 1, AttributeSuffix: secretSuffix},
			}},
			{Identification: secretID, Attributes: business.BatchAttributes{
				{AttributeName: secretName, Value: secretValue, SortOrder: 1, AttributeSuffix: secretSuffix},
			}},
		}}
	}
	cases := map[string]func(in *business.BatchPayslipRequest){
		"identification empty": func(in *business.BatchPayslipRequest) { in.Employees[1].Identification = "" },
		"identification long": func(in *business.BatchPayslipRequest) {
			in.Employees[1].Identification = strings.Repeat("ж", 51)
		},
		"identification long emoji": func(in *business.BatchPayslipRequest) {
			in.Employees[1].Identification = strings.Repeat("😀", 51)
		},
		"attributes missing": func(in *business.BatchPayslipRequest) { in.Employees[1].Attributes = nil },
		"attributeName empty": func(in *business.BatchPayslipRequest) {
			in.Employees[1].Attributes[0].AttributeName = ""
		},
		"sortOrder negative": func(in *business.BatchPayslipRequest) {
			in.Employees[1].Attributes[0].SortOrder = -987654321
		},
		"period": func(in *business.BatchPayslipRequest) { in.Period = "2026-13" },
	}
	for name, mutate := range cases {
		t.Run("upload "+name, func(t *testing.T) {
			in := rich()
			mutate(&in)
			err := uploadRefusal(t, in)
			for _, secret := range secrets {
				assert.NotContains(t, err.Error(), secret)
			}
			assert.NotContains(t, err.Error(), "2026")
		})
	}

	t.Run("upload: too many employees", func(t *testing.T) {
		in := payslipRequest(1001)
		in.Employees[0].Identification = secretID
		err := uploadRefusal(t, in)
		assert.NotContains(t, err.Error(), secretID)
		assert.NotContains(t, err.Error(), "1001")
	})
	t.Run("delete: no identifications", func(t *testing.T) {
		err := deleteRefusal(t, business.DeletePayslipsRequest{Period: "2026-01"})
		assert.NotContains(t, err.Error(), "2026")
	})
	t.Run("delete: period", func(t *testing.T) {
		err := deleteRefusal(t, business.DeletePayslipsRequest{
			Period: "2026-13", Identifications: []string{secretID, "6666"},
		})
		for _, secret := range secrets {
			assert.NotContains(t, err.Error(), secret)
		}
	})
	for name, call := range periodCalls() {
		t.Run("period of "+name, func(t *testing.T) {
			c, rec := newRecorder(t)
			err := call(t, c, "2026-13")
			requireRefused(t, err, rec)
			assert.NotContains(t, err.Error(), "2026")
			assert.NotContains(t, err.Error(), "13")
		})
	}
}
