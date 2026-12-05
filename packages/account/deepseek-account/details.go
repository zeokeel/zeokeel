// Port of DSH packages/account/deepseek-account/src/details.ts.
//
// Platform Web profile and wallet queries projected for account UI consumers.

package deepseekaccount

import (
	"context"
	"encoding/json"
	"regexp"
)

// decimal: balance and amount arrive as strings that Platform's Web client
// passes to big.js, whose decimal grammar also accepts an omitted integer or
// fraction part and a decimal exponent (0E-16, 1e+3).
var decimal = regexp.MustCompile(`(?i)^-?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$`)

// platformUser is the parsed `user` schema.
type platformUser struct {
	id           *string
	email        string
	mobile       string
	mobileNumber string
	name         *string
	picture      *string
}

// parseUser is the zod `user` schema: id nullish, email string, mobile and
// mobile_number optional, id_profile nullish {name: string|null, picture nullish}.
func parseUser(raw json.RawMessage) (platformUser, []issue) {
	var out platformUser
	fields, ok := object(raw)
	if !ok {
		return out, []issue{typeIssue()}
	}
	var issues []issue
	var good bool
	if out.id, good = nullishString(fields["id"]); !good {
		issues = append(issues, typeIssue("id"))
	}
	if out.email, good = str(fields["email"]); !good {
		issues = append(issues, typeIssue("email"))
	}
	if out.mobile, good = optionalString(fields["mobile"]); !good {
		issues = append(issues, typeIssue("mobile"))
	}
	if out.mobileNumber, good = optionalString(fields["mobile_number"]); !good {
		issues = append(issues, typeIssue("mobile_number"))
	}
	if raw := fields["id_profile"]; present(raw) && !isNull(raw) {
		identity, ok := object(raw)
		if !ok {
			issues = append(issues, typeIssue("id_profile"))
		} else {
			if out.name, good = nullableString(identity["name"]); !good || absent(identity["name"]) {
				issues = append(issues, typeIssue("id_profile", "name"))
			}
			if out.picture, good = nullishString(identity["picture"]); !good {
				issues = append(issues, typeIssue("id_profile", "picture"))
			}
		}
	}
	return out, issues
}

// profile projects Platform user data without retaining credentials or
// unneeded fields; an invalid value fails with `protocol`.
func profile(raw json.RawMessage) (AccountProfile, error) {
	user, issues := parseUser(raw)
	if issues != nil {
		return AccountProfile{}, NewPlatformAuthError(ErrorProtocol)
	}
	return projectProfile(user), nil
}

func orNull(values ...string) *string {
	for _, value := range values {
		if value != "" {
			return &value
		}
	}
	return nil
}

func projectProfile(user platformUser) AccountProfile {
	out := AccountProfile{Contact: orNull(user.mobile, user.mobileNumber, user.email)}
	if user.id != nil {
		id := *user.id
		out.ID = &id
	}
	if user.picture != nil {
		out.AvatarURL = orNull(*user.picture)
	}
	if user.name != nil {
		out.Name = orNull(*user.name)
	}
	return out
}

func accountPayloadRejected(field string, issues []issue) error {
	reportError("[deepseek-account] "+field+" schema rejected", map[string]any{"issues": issues})
	return NewPlatformAuthError(ErrorProtocol)
}

// parseWallets is `z.array(wallet)`.
func parseWallets(raw json.RawMessage, key string) ([]AccountWallet, []issue) {
	items, ok := array(raw)
	if !ok {
		return nil, []issue{typeIssue(key)}
	}
	var issues []issue
	out := make([]AccountWallet, 0, len(items))
	for index, item := range items {
		fields, ok := object(item)
		if !ok {
			issues = append(issues, typeIssue(key, index))
			continue
		}
		currency, ok := str(fields["currency"])
		if !ok || (currency != "CNY" && currency != "USD") {
			issues = append(issues, issue{Path: []any{key, index, "currency"}, Code: "invalid_value"})
		}
		balance, ok := str(fields["balance"])
		if !ok {
			issues = append(issues, typeIssue(key, index, "balance"))
		} else if !decimal.MatchString(balance) {
			issues = append(issues, issue{Path: []any{key, index, "balance"}, Code: "invalid_format"})
		}
		out = append(out, AccountWallet{Currency: currency, Balance: balance})
	}
	return out, issues
}

func parseProfileDetail(raw json.RawMessage) (ProfileOutcome, error) {
	user, issues := parseUser(raw)
	if issues != nil {
		return ProfileOutcome{}, accountPayloadRejected("profile", issues)
	}
	value := projectProfile(user)
	return ProfileOutcome{Status: OutcomeReady, Value: &value}, nil
}

func parseBalanceDetail(raw json.RawMessage) (BalanceOutcome, error) {
	fields, ok := object(raw)
	if !ok {
		return BalanceOutcome{}, accountPayloadRejected("balance", []issue{typeIssue()})
	}
	normal, issues := parseWallets(fields["normal_wallets"], "normal_wallets")
	bonus, bonusIssues := parseWallets(fields["bonus_wallets"], "bonus_wallets")
	if issues = append(issues, bonusIssues...); issues != nil {
		return BalanceOutcome{}, accountPayloadRejected("balance", issues)
	}
	return BalanceOutcome{Status: OutcomeReady, Value: normal, BonusWallets: bonus}, nil
}

// readProfileDetail reads the profile without waiting for the balance
// query; failure never becomes a value. Only an authenticated credential
// rejection fails.
func readProfileDetail(ctx context.Context, origin, token string, headers map[string]string) (ProfileOutcome, error) {
	raw, err := requestAccount(ctx, origin, pathCurrentUser, token, headers)
	if err == nil {
		var outcome ProfileOutcome
		if outcome, err = parseProfileDetail(raw); err == nil {
			return outcome, nil
		}
	}
	if IsAccountUnauthorized(err) {
		return ProfileOutcome{}, err
	}
	return ProfileOutcome{Status: OutcomeFailed}, nil
}

// readBalanceDetail reads recharge and bonus wallet balances; failure never
// becomes a zero balance. Only an authenticated credential rejection fails.
func readBalanceDetail(ctx context.Context, origin, token string, headers map[string]string) (BalanceOutcome, error) {
	raw, err := requestAccount(ctx, origin, pathUserSummary, token, headers)
	if err == nil {
		var outcome BalanceOutcome
		if outcome, err = parseBalanceDetail(raw); err == nil {
			return outcome, nil
		}
	}
	if IsAccountUnauthorized(err) {
		return BalanceOutcome{}, err
	}
	return BalanceOutcome{Status: OutcomeFailed}, nil
}
