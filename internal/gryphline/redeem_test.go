package gryphline

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClaimAttendanceMissingCodeFails(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantErr    bool
		wantClaimed bool
	}{
		{
			name:    "empty object http 200 must fail",
			status:  http.StatusOK,
			body:    `{}`,
			wantErr: true,
		},
		{
			name:    "maintenance message without code must fail",
			status:  http.StatusOK,
			body:    `{"message":"maintenance"}`,
			wantErr: true,
		},
		{
			name:        "http 403 code 10001 is already claimed",
			status:      http.StatusForbidden,
			body:        `{"code":10001,"message":"请勿重复签到！"}`,
			wantErr:     false,
			wantClaimed: true,
		},
		{
			name:        "explicit code 0 http 200 succeeds",
			status:      http.StatusOK,
			body:        `{"code":0,"message":"OK","data":{"awardIds":[{"id":"a1","type":1}],"resourceInfoMap":{"a1":{"id":"a1","name":"Oroberyl","count":30}}}}`,
			wantErr:     false,
			wantClaimed: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient()
			c.HTTP = &http.Client{
				Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: tc.status,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(tc.body)),
					}, nil
				}),
			}
			res, err := c.ClaimAttendanceV2(context.Background(), &SKPortSession{Cred: "c", Salt: "s"}, "3_1_2")
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got result %+v", res)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if res.AlreadyClaimed != tc.wantClaimed {
				t.Fatalf("AlreadyClaimed = %v, want %v", res.AlreadyClaimed, tc.wantClaimed)
			}
		})
	}
}

func TestRedeemOutcomeClassification(t *testing.T) {
	tests := []struct {
		name       string
		httpStatus int
		rawJSON    string
		want       RedeemOutcome
	}{
		{
			name:       "success",
			httpStatus: http.StatusOK,
			rawJSON:    `{"code":0,"data":{"claimType":"mail"},"msg":""}`,
			want:       RedeemOutcomeSuccess,
		},
		{
			name:       "already used",
			httpStatus: http.StatusOK,
			rawJSON:    `{"code":11005,"msg":"The code has already been used by you.","data":{}}`,
			want:       RedeemOutcomeAlreadyUsed,
		},
		{
			name:       "not found",
			httpStatus: http.StatusOK,
			rawJSON:    `{"code":11003,"msg":"Redeem code not found","data":{}}`,
			want:       RedeemOutcomeInvalid,
		},
		{
			name:       "platform not allowed",
			httpStatus: http.StatusOK,
			rawJSON:    `{"code":11009,"msg":"Platform iOS is not allowed","data":{}}`,
			want:       RedeemOutcomePlatformNotAllowed,
		},
		{
			name:       "http 400 parameter error without code field is non-permanent failure",
			httpStatus: http.StatusBadRequest,
			rawJSON:    `{"message":"Parameter Error","error":"Bad Request","statusCode":400}`,
			want:       RedeemOutcomeFailed,
		},
		{
			name:       "http 500 error",
			httpStatus: http.StatusInternalServerError,
			rawJSON:    `{"message":"Internal Server Error"}`,
			want:       RedeemOutcomeFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var resp RedeemResponse
			if err := json.Unmarshal([]byte(tc.rawJSON), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			resp.HTTPStatus = tc.httpStatus
			if got := resp.Outcome(); got != tc.want {
				t.Fatalf("Outcome() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCheckASEnvelopeAuthClassification(t *testing.T) {
	statusExpired := 3
	err := checkASEnvelope("/user/oauth2/v2/grant", http.StatusUnauthorized, asStatusEnvelope{
		Status: &statusExpired,
		Msg:    "Login status expired.",
	})
	if !IsAuthError(err) {
		t.Fatalf("expected IsAuthError=true for status=3 / 401, got %v", err)
	}

	errBadFormat := checkASEnvelope("/user/oauth2/v2/grant", http.StatusBadRequest, asStatusEnvelope{
		Message: "Key: 'GrantV2Req.token' Error:Field validation for 'token' failed on the 'base64' tag",
	})
	if !IsAuthError(errBadFormat) {
		t.Fatalf("expected IsAuthError=true for malformed token 400, got %v", errBadFormat)
	}

	errServer := checkASEnvelope("/user/oauth2/v2/grant", http.StatusBadGateway, asStatusEnvelope{
		Message: "Bad Gateway",
	})
	if IsAuthError(errServer) {
		t.Fatalf("expected IsAuthError=false for 502, got %v", errServer)
	}
}
