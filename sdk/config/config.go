// Package config provides strongly-typed, fail-fast configuration loading from
// YAML files and environment variables. Environment-dependent values and
// secrets must never carry silent defaults in code and fail immediately when
// omitted.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const redactedMask = "[REDACTED]"

// Secret holds a sensitive configuration string (such as a DSN, signing key,
// or service credential). It masks itself in string formatting, structured
// logging, and text/JSON marshaling; callers must explicitly call Value() when
// passing the raw secret to a driver or cryptographic API.
type Secret string

// Value returns the raw underlying secret string.
func (s Secret) Value() string {
	return string(s)
}

// IsZero reports whether the secret is empty or whitespace-only.
func (s Secret) IsZero() bool {
	return strings.TrimSpace(string(s)) == ""
}

// String implements fmt.Stringer without exposing the raw secret.
func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return redactedMask
}

// GoString implements fmt.GoStringer without exposing the raw secret.
func (s Secret) GoString() string {
	if s == "" {
		return ""
	}
	return redactedMask
}

// LogValue implements slog.LogValuer so structured logs never leak the secret.
func (s Secret) LogValue() slog.Value {
	if s == "" {
		return slog.StringValue("")
	}
	return slog.StringValue(redactedMask)
}

// MarshalText implements encoding.TextMarshaler without exposing the raw secret.
func (s Secret) MarshalText() ([]byte, error) {
	if s == "" {
		return []byte{}, nil
	}
	return []byte(redactedMask), nil
}

// UnmarshalText implements encoding.TextUnmarshaler for YAML/JSON/text decoding.
func (s *Secret) UnmarshalText(text []byte) error {
	*s = Secret(text)
	return nil
}

// Validator may be implemented by configuration structs to enforce domain
// invariants during Load.
type Validator interface {
	Validate() error
}

// Option customizes configuration loading behavior.
type Option func(*loadOptions)

type loadOptions struct {
	envLookup func(string) (string, bool)
	envPrefix string
	yamlFiles []string
	yamlBytes [][]byte
}

// WithEnvLookup overrides the environment lookup function (defaults to os.LookupEnv).
func WithEnvLookup(fn func(string) (string, bool)) Option {
	return func(o *loadOptions) {
		if fn != nil {
			o.envLookup = fn
		}
	}
}

// WithEnvPrefix prepends prefix to every env struct tag before lookup.
func WithEnvPrefix(prefix string) Option {
	return func(o *loadOptions) {
		o.envPrefix = prefix
	}
}

// WithYAMLFile loads a YAML file before applying environment overrides.
func WithYAMLFile(path string) Option {
	return func(o *loadOptions) {
		if strings.TrimSpace(path) != "" {
			o.yamlFiles = append(o.yamlFiles, path)
		}
	}
}

// WithYAMLBytes decodes raw YAML bytes before applying environment overrides.
func WithYAMLBytes(data []byte) Option {
	return func(o *loadOptions) {
		if len(bytes.TrimSpace(data)) > 0 {
			o.yamlBytes = append(o.yamlBytes, data)
		}
	}
}

// Load decodes configuration into T, applying optional YAML inputs, environment
// variable overrides, safe non-secret defaults, required-field checks, and any
// Validator hooks. It returns a joined error listing every failure found.
func Load[T any](opts ...Option) (T, error) {
	var cfg T
	rv := reflect.ValueOf(&cfg).Elem()
	if rv.Kind() != reflect.Struct {
		return cfg, fmt.Errorf("config: target type %T must be a struct", cfg)
	}

	options := &loadOptions{
		envLookup: os.LookupEnv,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(options)
		}
	}

	for _, path := range options.yamlFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("config: read yaml file %q: %w", path, err)
		}
		if err := decodeYAMLStrict(data, &cfg, path); err != nil {
			return cfg, err
		}
	}
	for i, data := range options.yamlBytes {
		if err := decodeYAMLStrict(data, &cfg, fmt.Sprintf("inline#%d", i+1)); err != nil {
			return cfg, err
		}
	}

	var errs []error
	bindStruct(rv, "", options, &errs)
	validateStruct(rv, "", &errs)

	if len(errs) > 0 {
		return cfg, errors.Join(errs...)
	}
	return cfg, nil
}

// MustLoad calls Load and panics with the configuration error if loading fails.
func MustLoad[T any](opts ...Option) T {
	cfg, err := Load[T](opts...)
	if err != nil {
		panic(fmt.Sprintf("config: fatal startup error: %v", err))
	}
	return cfg
}

func decodeYAMLStrict(data []byte, target any, source string) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("config: decode yaml (%s): %w", source, err)
	}
	return nil
}

var (
	secretType   = reflect.TypeFor[Secret]()
	durationType = reflect.TypeFor[time.Duration]()
	urlPtrType   = reflect.TypeFor[*url.URL]()
)

func bindStruct(rv reflect.Value, pathPrefix string, opts *loadOptions, errs *[]error) {
	rt := rv.Type()
	for i := range rt.NumField() {
		sf := rt.Field(i)
		if !sf.IsExported() {
			continue
		}
		fv := rv.Field(i)
		fieldPath := sf.Name
		if pathPrefix != "" {
			fieldPath = pathPrefix + "." + sf.Name
		}

		envKey := strings.TrimSpace(sf.Tag.Get("env"))
		if envKey != "" && opts.envPrefix != "" {
			envKey = opts.envPrefix + envKey
		}
		defaultVal, hasDefault := sf.Tag.Lookup("default")
		required := strings.EqualFold(strings.TrimSpace(sf.Tag.Get("required")), "true")

		// Enforce structural invariants: secrets and required fields must never carry hardcoded defaults.
		if hasDefault && fv.Type() == secretType {
			*errs = append(*errs, fmt.Errorf("config: field %s of type Secret must not declare a default tag", fieldPath))
			continue
		}
		if hasDefault && required {
			*errs = append(*errs, fmt.Errorf("config: field %s cannot be both required and declare a default tag", fieldPath))
			continue
		}

		// Recurse into nested structs (excluding special scalar types).
		if isNestedStruct(fv.Type()) {
			bindStruct(fv, fieldPath, opts, errs)
			continue
		}
		if fv.Kind() == reflect.Pointer && isNestedStruct(fv.Type().Elem()) {
			if fv.IsNil() {
				if required {
					*errs = append(*errs, fmt.Errorf("config: required struct %s is missing", fieldPath))
				}
				continue
			}
			bindStruct(fv.Elem(), fieldPath, opts, errs)
			continue
		}

		// Apply environment override when present.
		if envKey != "" {
			if raw, ok := opts.envLookup(envKey); ok {
				if err := setFieldValue(fv, raw); err != nil {
					*errs = append(*errs, fmt.Errorf("config: invalid value for %s (env %s): %w", fieldPath, envKey, err))
				}
			}
		}

		// Apply safe default only when the field is still zero after YAML and env.
		if hasDefault && isEmptyValue(fv) {
			if err := setFieldValue(fv, defaultVal); err != nil {
				*errs = append(*errs, fmt.Errorf("config: invalid default for %s: %w", fieldPath, err))
			}
		}

		if required && isEmptyValue(fv) {
			if envKey != "" {
				*errs = append(*errs, fmt.Errorf("config: required field %s (env %s) is missing or empty", fieldPath, envKey))
			} else {
				*errs = append(*errs, fmt.Errorf("config: required field %s is missing or empty", fieldPath))
			}
		}
	}
}

func validateStruct(rv reflect.Value, pathPrefix string, errs *[]error) {
	if rv.CanAddr() {
		if v, ok := rv.Addr().Interface().(Validator); ok {
			if err := v.Validate(); err != nil {
				if pathPrefix != "" {
					*errs = append(*errs, fmt.Errorf("config: validate %s: %w", pathPrefix, err))
				} else {
					*errs = append(*errs, fmt.Errorf("config: validate: %w", err))
				}
			}
		}
	}

	rt := rv.Type()
	for i := range rt.NumField() {
		sf := rt.Field(i)
		if !sf.IsExported() {
			continue
		}
		fv := rv.Field(i)
		fieldPath := sf.Name
		if pathPrefix != "" {
			fieldPath = pathPrefix + "." + sf.Name
		}
		if isNestedStruct(fv.Type()) {
			validateStruct(fv, fieldPath, errs)
		} else if fv.Kind() == reflect.Pointer && !fv.IsNil() && isNestedStruct(fv.Type().Elem()) {
			validateStruct(fv.Elem(), fieldPath, errs)
		}
	}
}

func isNestedStruct(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	return t != reflect.TypeFor[time.Time]()
}

func isEmptyValue(v reflect.Value) bool {
	if v.Type() == secretType {
		return v.Interface().(Secret).IsZero()
	}
	switch v.Kind() {
	case reflect.String:
		return strings.TrimSpace(v.String()) == ""
	case reflect.Slice, reflect.Map:
		return v.Len() == 0
	case reflect.Pointer, reflect.Interface:
		return v.IsNil()
	default:
		return v.IsZero()
	}
}

func setFieldValue(fv reflect.Value, raw string) error {
	switch fv.Type() {
	case secretType:
		fv.Set(reflect.ValueOf(Secret(raw)))
		return nil
	case durationType:
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil {
			return err
		}
		fv.SetInt(int64(d))
		return nil
	case urlPtrType:
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			fv.SetZero()
			return nil
		}
		u, err := url.Parse(trimmed)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("must be an absolute URL with scheme and host")
		}
		fv.Set(reflect.ValueOf(u))
		return nil
	}

	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return err
		}
		fv.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetUint(n)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(strings.TrimSpace(raw), fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetFloat(f)
	case reflect.Slice:
		if fv.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported slice element type %s", fv.Type().Elem())
		}
		parts := strings.Split(raw, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		fv.Set(reflect.ValueOf(out))
	default:
		return fmt.Errorf("unsupported field type %s", fv.Type())
	}
	return nil
}
