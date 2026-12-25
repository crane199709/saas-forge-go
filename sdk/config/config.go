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

	// Track YAML paths explicitly present in source documents so explicit zero
	// values (false, 0, 0s) are preserved instead of overwritten by default tags.
	yamlPresent := make(map[string]bool)

	for _, path := range options.yamlFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("config: read yaml file %q: %w", path, err)
		}
		if err := decodeYAMLStrict(data, &cfg, path, yamlPresent); err != nil {
			return cfg, err
		}
	}
	for i, data := range options.yamlBytes {
		if err := decodeYAMLStrict(data, &cfg, fmt.Sprintf("inline#%d", i+1), yamlPresent); err != nil {
			return cfg, err
		}
	}

	var errs []error
	bindStruct(rv, "", "", yamlPresent, options, &errs)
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

func decodeYAMLStrict(data []byte, target any, source string, present map[string]bool) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("config: decode yaml (%s): %w", source, err)
	}
	collectYAMLPaths(&root, "", present)

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("config: decode yaml (%s): %w", source, err)
	}
	return nil
}

func collectYAMLPaths(node *yaml.Node, prefix string, present map[string]bool) {
	if node == nil {
		return
	}
	if node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		collectYAMLPaths(node.Content[0], prefix, present)
		return
	}
	if node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i].Value
		v := node.Content[i+1]
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		if v.Tag != "!!null" {
			present[path] = true
		}
		if v.Kind == yaml.MappingNode {
			collectYAMLPaths(v, path, present)
		}
	}
}

var (
	secretType   = reflect.TypeFor[Secret]()
	durationType = reflect.TypeFor[time.Duration]()
)

func bindStruct(
	rv reflect.Value,
	fieldPrefix string,
	yamlPrefix string,
	yamlPresent map[string]bool,
	opts *loadOptions,
	errs *[]error,
) {
	rt := rv.Type()
	for i := range rt.NumField() {
		sf := rt.Field(i)
		if !sf.IsExported() {
			continue
		}
		fv := rv.Field(i)
		fieldPath := sf.Name
		if fieldPrefix != "" {
			fieldPath = fieldPrefix + "." + sf.Name
		}

		yKey := yamlFieldName(sf)
		yPath := yKey
		if yamlPrefix != "" && yKey != "" {
			yPath = yamlPrefix + "." + yKey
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
			bindStruct(fv, fieldPath, yPath, yamlPresent, opts, errs)
			continue
		}
		if fv.Kind() == reflect.Pointer && isNestedStruct(fv.Type().Elem()) {
			if fv.IsNil() {
				if required || hasAnyEnvValue(fv.Type().Elem(), opts) {
					fv.Set(reflect.New(fv.Type().Elem()))
				} else {
					continue
				}
			}
			bindStruct(fv.Elem(), fieldPath, yPath, yamlPresent, opts, errs)
			continue
		}

		envProvided := false
		parseFailed := false
		if envKey != "" {
			if raw, ok := opts.envLookup(envKey); ok {
				envProvided = true
				if err := setFieldValue(fv, raw); err != nil {
					parseFailed = true
					*errs = append(*errs, fmt.Errorf("config: invalid value for %s (env %s): %w", fieldPath, envKey, err))
				}
			}
		}
		if parseFailed {
			continue
		}

		explicitlySet := envProvided || (yPath != "" && yamlPresent[yPath])

		// Apply safe default only when neither YAML nor env explicitly supplied a value.
		if hasDefault && !explicitlySet && isEmptyValue(fv) {
			if err := setFieldValue(fv, defaultVal); err != nil {
				*errs = append(*errs, fmt.Errorf("config: invalid default for %s: %w", fieldPath, err))
				continue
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

func hasAnyEnvValue(rt reflect.Type, opts *loadOptions) bool {
	for i := range rt.NumField() {
		sf := rt.Field(i)
		if !sf.IsExported() {
			continue
		}
		if envKey := strings.TrimSpace(sf.Tag.Get("env")); envKey != "" {
			if opts.envPrefix != "" {
				envKey = opts.envPrefix + envKey
			}
			if _, ok := opts.envLookup(envKey); ok {
				return true
			}
		}
		ft := sf.Type
		if isNestedStruct(ft) && hasAnyEnvValue(ft, opts) {
			return true
		}
		if ft.Kind() == reflect.Pointer && isNestedStruct(ft.Elem()) && hasAnyEnvValue(ft.Elem(), opts) {
			return true
		}
	}
	return false
}

func yamlFieldName(sf reflect.StructField) string {
	tag := sf.Tag.Get("yaml")
	if tag == "-" {
		return ""
	}
	if tag != "" {
		name, _, _ := strings.Cut(tag, ",")
		if name != "" {
			return name
		}
	}
	return strings.ToLower(sf.Name)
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
