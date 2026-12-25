// Package config 提供强类型、快速失败（fail-fast）的配置加载能力，支持从 YAML 文件和环境变量加载配置。
// 遵循平台安全约定：随环境变化的地址、连接串与密钥不得在代码中提供默认值，缺失时必须在启动阶段立即报错。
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

// Secret 封装敏感配置字符串（例如数据库 DSN、签名密钥或 Service Credential）。
// 通过实现多个标准库接口，Secret 在字符串格式化、结构化日志及文本/JSON 序列化时会自动脱敏为 "[REDACTED]"；
// 仅在真正需要将原始凭证传给数据库驱动或加密 API 时，由调用方显式调用 Value() 获取原值。
type Secret string

// Value 返回底层未脱敏的原始敏感字符串。调用方应避免将其打印到日志或错误信息中。
func (s Secret) Value() string {
	return string(s)
}

// IsZero 判断敏感字符串是否为空或仅包含空白字符。
func (s Secret) IsZero() bool {
	return strings.TrimSpace(string(s)) == ""
}

// String 实现 fmt.Stringer 接口（%s / %v 格式化时自动调用），防止误打印原值。
func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return redactedMask
}

// GoString 实现 fmt.GoStringer 接口（%#v 调试格式化时自动调用），防止调试日志泄露原值。
func (s Secret) GoString() string {
	if s == "" {
		return ""
	}
	return redactedMask
}

// LogValue 实现 slog.LogValuer 接口，确保 Go 结构化日志（log/slog）输出该类型时始终脱敏。
func (s Secret) LogValue() slog.Value {
	if s == "" {
		return slog.StringValue("")
	}
	return slog.StringValue(redactedMask)
}

// MarshalText 实现 encoding.TextMarshaler 接口，使 JSON/YAML 等序列化器在编码 Secret 时输出脱敏占位符。
func (s Secret) MarshalText() ([]byte, error) {
	if s == "" {
		return []byte{}, nil
	}
	return []byte(redactedMask), nil
}

// UnmarshalText 实现 encoding.TextUnmarshaler 接口，允许 YAML/JSON 解码器直接将明文配置解析到 Secret 字段中。
// 注意：由于需要修改接收者本身，此处必须使用指针接收者 *Secret。
func (s *Secret) UnmarshalText(text []byte) error {
	*s = Secret(text)
	return nil
}

// Validator 是配置结构体可选实现的校验接口；Load 在完成字段绑定后会自动调用 Validate 检查业务不变量。
type Validator interface {
	Validate() error
}

// Option 是 Go 中常见的「函数式选项模式（Functional Options）」，用于按需定制配置加载行为。
type Option func(*loadOptions)

type loadOptions struct {
	envLookup func(string) (string, bool) // 环境变量查询函数，默认使用 os.LookupEnv，测试时可替换为内存 map
	envPrefix string                      // 统一的环境变量名前缀（可选）
	yamlFiles []string                    // 待加载的 YAML 文件路径列表
	yamlBytes [][]byte                    // 待加载的内联 YAML 字节切片列表
}

// WithEnvLookup 覆盖默认的环境变量查询函数（默认为 os.LookupEnv），便于单元测试隔离外部环境。
func WithEnvLookup(fn func(string) (string, bool)) Option {
	return func(o *loadOptions) {
		if fn != nil {
			o.envLookup = fn
		}
	}
}

// WithEnvPrefix 为所有结构体字段上的 env tag 统一添加前缀后再查询环境变量。
func WithEnvPrefix(prefix string) Option {
	return func(o *loadOptions) {
		o.envPrefix = prefix
	}
}

// WithYAMLFile 指定一个 YAML 配置文件；YAML 值会先加载，随后可被环境变量覆盖。
func WithYAMLFile(path string) Option {
	return func(o *loadOptions) {
		if strings.TrimSpace(path) != "" {
			o.yamlFiles = append(o.yamlFiles, path)
		}
	}
}

// WithYAMLBytes 直接传入原始 YAML 字节内容（常见于测试或内嵌配置），同样会先于环境变量生效。
func WithYAMLBytes(data []byte) Option {
	return func(o *loadOptions) {
		if len(bytes.TrimSpace(data)) > 0 {
			o.yamlBytes = append(o.yamlBytes, data)
		}
	}
}

// Load 使用 Go 泛型 [T any] 将配置加载到目标结构体 T 中。
// 执行顺序：1) 严格解码 YAML；2) 应用环境变量覆盖；3) 为未显式赋值的安全字段填充 default tag；
// 4) 校验 required 必填项与安全约束；5) 递归执行自定义 Validator.Validate()。
// 若发现多处错误，会通过 errors.Join 一次性汇总返回，方便启动排查。
func Load[T any](opts ...Option) (T, error) {
	var cfg T
	// reflect.ValueOf(&cfg).Elem() 获取可寻址、可修改的 cfg 反射值（直接传 cfg 只能得到只读副本）。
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

	// 记录 YAML 源文档中显式出现过的字段路径，这样用户在 YAML 中显式写出的零值
	//（如 false、0、0s）会被保留，而不会被结构体上的 default tag 误覆盖。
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

// MustLoad 调用 Load；若加载失败则直接 panic 中止进程。
// 在 Go 中以 Must 开头的函数惯例表示「失败即 panic」，适合服务 main() 启动阶段使用。
func MustLoad[T any](opts ...Option) T {
	cfg, err := Load[T](opts...)
	if err != nil {
		panic(fmt.Sprintf("config: fatal startup error: %v", err))
	}
	return cfg
}

// decodeYAMLStrict 严格解析 YAML 文档：先扫描 AST 记录所有显式非 null 键路径，
// 再启用 KnownFields(true) 解码，遇到未知配置项立即报错，防止拼写错误静默失效。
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

// collectYAMLPaths 递归遍历 YAML 节点树，将所有显式配置且非 null 的键路径（如 "database.max_conns"）写入 present。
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
	// MappingNode 的 Content 按 [key0, val0, key1, val1, ...] 成对排列，因此步长为 2。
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

// 预先缓存特殊类型的 reflect.Type，避免在递归遍历字段时反复查找。
var (
	secretType   = reflect.TypeFor[Secret]()
	durationType = reflect.TypeFor[time.Duration]()
)

// bindStruct 利用反射递归遍历结构体所有导出字段，完成环境变量覆盖、默认值回填与必填校验。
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
		// 跳过未导出（小写开头）的私有字段，反射无法从包外修改它们。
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

		// 强制执行安全与结构不变量：Secret 敏感字段和 required 必填字段都禁止声明硬编码默认值。
		if hasDefault && fv.Type() == secretType {
			*errs = append(*errs, fmt.Errorf("config: field %s of type Secret must not declare a default tag", fieldPath))
			continue
		}
		if hasDefault && required {
			*errs = append(*errs, fmt.Errorf("config: field %s cannot be both required and declare a default tag", fieldPath))
			continue
		}

		// 递归进入嵌套结构体（排除 time.Time 这类应作为标量处理的标准库结构体）。
		if isNestedStruct(fv.Type()) {
			bindStruct(fv, fieldPath, yPath, yamlPresent, opts, errs)
			continue
		}
		// 若为指向嵌套结构体的指针（如 *tlsConfig）：当指针为 nil 时，
		// 仅在该子配置标记为 required 或其下存在环境变量时才自动分配实例，否则保持 nil 表示未启用。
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
		// 若环境变量解析失败，直接跳过后续默认值与必填检查，避免在同一字段上重复报出误导性的“缺失”错误。
		if parseFailed {
			continue
		}

		explicitlySet := envProvided || (yPath != "" && yamlPresent[yPath])

		// 仅当 YAML 与环境变量都未显式赋值、且字段当前为空时，才应用安全的 default tag。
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

// hasAnyEnvValue 预检嵌套结构体类型中是否存在任意字段对应的环境变量，用于决定是否为 nil 指针子结构体分配内存。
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

// yamlFieldName 解析结构体字段对应的 YAML 键名（未写 yaml tag 时按 yaml.v3 惯例取小写字段名）。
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

// validateStruct 递归检查结构体及所有非空嵌套子结构体是否实现了 Validator 接口并执行校验。
func validateStruct(rv reflect.Value, pathPrefix string, errs *[]error) {
	// 通过 rv.Addr() 获取指针接口，从而同时兼容值接收者和指针接收者实现的 Validate() 方法。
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

// isNestedStruct 判断类型是否为需要递归展开的嵌套配置结构体（排除 time.Time 等标量结构体）。
func isNestedStruct(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	return t != reflect.TypeFor[time.Time]()
}

// isEmptyValue 判断字段值是否为空（字符串与 Secret 还会拒绝纯空白字符）。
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

// setFieldValue 将字符串形式的配置值（来自环境变量或 default tag）解析并写入目标反射字段 fv。
func setFieldValue(fv reflect.Value, raw string) error {
	// 优先处理具名特殊类型（如 Secret、time.Duration，其底层 Kind 分别是 string 和 int64）。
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
		// 字符串切片按逗号分隔并自动去除每项首尾空白（如 ALLOW_ORIGINS="https://a, https://b"）。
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
