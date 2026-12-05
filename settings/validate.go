package settings

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

func anyValue(string) error { return nil }

func nonEmpty(s string) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("must not be empty")
	}
	return nil
}

func oneOf(opts ...string) func(string) error {
	return func(s string) error {
		for _, o := range opts {
			if s == o {
				return nil
			}
		}
		return fmt.Errorf("%q is not valid: want %s", s, strings.Join(opts, "|"))
	}
}

func validURL(s string) error {
	u, err := url.Parse(s)
	if err == nil && u.User != nil {
		return fmt.Errorf("must not contain credentials (user:password@); store keys with `jas auth add`")
	}
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q is not a valid http(s) URL", s)
	}
	return nil
}

// emptyOrOneOf accepts "" or one of opts (reasoning_effort).
func emptyOrOneOf(opts ...string) func(string) error {
	inner := oneOf(opts...)
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		return inner(s)
	}
}

// emptyOrURL accepts "" or a credential-free http(s) URL (search_base_url).
func emptyOrURL(s string) error {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return validURL(s)
}

func positiveInt(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return fmt.Errorf("%q is not valid: want a positive integer", s)
	}
	return nil
}

func nonNegativeInt(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return fmt.Errorf("%q is not valid: want an integer >= 0", s)
	}
	return nil
}

// fractionOpen accepts 0 < x <= 1.
func fractionOpen(s string) error {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > 1 {
		return fmt.Errorf("%q is not valid: want a number above 0 and at most 1", s)
	}
	return nil
}
