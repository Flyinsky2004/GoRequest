package sdkgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Note: Python 3.11+ runtime/loopback execution tests are intentionally omitted
// here because this verification suite avoids t.Skip and external Python
// execution is not assumed or run during build-only verification. Run generated
// verify.py separately against a loopback server when Python 3.11+ is present.

func pyOptions(t *testing.T) Options {
	t.Helper()
	opts := richOptions(t)
	opts.Language = LanguagePython
	return opts
}

func pyFileByPath(t *testing.T, res *Result, rel string) File {
	t.Helper()
	for _, f := range res.Files {
		if f.RelPath == rel {
			return f
		}
	}
	t.Fatalf("generated file %q not found; have %v", rel, filePaths(res))
	return File{}
}

func TestPythonNormalizeLanguageAndTemplateVersion(t *testing.T) {
	for _, input := range []Language{LanguagePython, "py", " PYTHON ", "Py"} {
		got, err := normalizeLanguage(input)
		if err != nil {
			t.Fatalf("normalizeLanguage(%q): %v", input, err)
		}
		if got != LanguagePython {
			t.Fatalf("normalizeLanguage(%q) = %q, want %q", input, got, LanguagePython)
		}
	}
	if TemplateVersionPython != "py/1" {
		t.Fatalf("TemplateVersionPython = %q, want py/1", TemplateVersionPython)
	}
	if got := TemplateVersionFor(LanguagePython); got != TemplateVersionPython {
		t.Fatalf("TemplateVersionFor(python) = %q, want %q", got, TemplateVersionPython)
	}
	if GeneratorVersion != "sdkgen/2" {
		t.Fatalf("GeneratorVersion = %q, want sdkgen/2", GeneratorVersion)
	}
	if _, err := normalizeLanguage("ruby"); err == nil || !strings.Contains(err.Error(), "python") {
		t.Fatalf("expected unsupported language error listing python, got %v", err)
	}
}

func TestPythonGenerationAndDeterminism(t *testing.T) {
	opts := pyOptions(t)
	res, err := Generate([]byte(richSpec), opts)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if res.Language != string(LanguagePython) {
		t.Fatalf("language = %q", res.Language)
	}
	if res.TemplateVersion != TemplateVersionPython {
		t.Fatalf("templateVersion = %q, want %q", res.TemplateVersion, TemplateVersionPython)
	}
	for _, rel := range []string{
		"README.md",
		"petapi/__init__.py",
		"petapi/client.py",
		"petapi/errors.py",
		"petapi/models.py",
		"petapi/operations.py",
		"pyproject.toml",
		"verify.py",
		ManifestName,
	} {
		pyFileByPath(t, res, rel)
	}

	models := string(pyFileByPath(t, res, "petapi/models.py").Content)
	for _, want := range []string{
		"from __future__ import annotations",
		"class _UnsetType:",
		"UNSET = _UnsetType()",
		"class PetStatus(StrEnum):",
		"@dataclass(kw_only=True)",
		"class ClosedThing:",
		"unexpected property ",
		"class Pet:",
		"tag: str | None | _UnsetType = UNSET",
		"nickname: str | None",
		"id: str",
		"additional_properties: dict[str, Any] = field(default_factory=dict)",
		"additional_properties_: str | _UnsetType = UNSET",
		"friends: list[Pet] | _UnsetType = UNSET",
		"class PetAudit:",
		"created_at: str",
		"updated_at: str",
		"PetUnion: TypeAlias = Union[Cat, Dog]",
		"unknown discriminator ",
		"Tags: TypeAlias = list[str]",
		"isinstance(value, bool)",
		"math.isfinite(value)",
	} {
		if !strings.Contains(models, want) {
			t.Fatalf("models.py missing %q:\n%s", want, models)
		}
	}

	client := string(pyFileByPath(t, res, "petapi/client.py").Content)
	for _, want := range []string{
		"import http.client",
		"ssl.create_default_context()",
		`_PATH_SAFE_CHARS = "-_.~$&+:=@"`,
		"urllib.parse.quote(value, safe=_PATH_SAFE_CHARS)",
		"urllib.parse.parse_qsl(parsed.query, keep_blank_values=True)",
		"urllib.parse.urlencode(all_query, doseq=False)",
		"def env_bearer_auth(",
		"def env_header_auth(",
		`os.environ.get(env_name, "")`,
		"def encode_path_value(",
		"def render_path(",
		`\A[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+\Z`,
		"fullmatch(name)",
		`conn.putheader("Content-Length", str(len(envelope.body)))`,
		"raise ResponseTooLargeError(self.max_response_bytes)",
		"raise RequestTimeoutError(effective_timeout)",
		"parse_constant=_reject_json_constant",
		"never retries",
		"never follows redirects automatically",
		"base_url must not embed credentials",
	} {
		if !strings.Contains(client, want) {
			t.Fatalf("client.py missing %q:\n%s", want, client)
		}
	}
	for _, forbidden := range []string{
		"check_hostname = False",
		"CERT_NONE",
		"_create_unverified_context",
	} {
		if strings.Contains(client, forbidden) {
			t.Fatalf("client.py must not weaken TLS with %q", forbidden)
		}
	}

	errorsPy := string(pyFileByPath(t, res, "petapi/errors.py").Content)
	for _, want := range []string{
		"class SDKError(Exception):",
		"class APIError(SDKError):",
		"class RequestTimeoutError(SDKError):",
		"class ResponseTooLargeError(SDKError):",
		"self.decode_error = decode_error",
	} {
		if !strings.Contains(errorsPy, want) {
			t.Fatalf("errors.py missing %q", want)
		}
	}
	if strings.Contains(errorsPy, "class TimeoutError(") {
		t.Fatal("errors.py must not shadow builtin TimeoutError")
	}

	ops := string(pyFileByPath(t, res, "petapi/operations.py").Content)
	for _, want := range []string{
		"def get_pet(",
		"def update_pet(",
		"def create_pet(",
		"def get_closed(",
		"def list_tags(",
		"def get_audit(",
		`encode_path_value(_format_scalar("str", pet_id, "petId"))`,
		`_query.append(("tags", _format_scalar("str", _item, "tags")))`,
		`_headers.append(("X-Trace", _format_scalar("str", x_trace, "X-Trace")))`,
		`render_path("/用户/{编号}", _path_values)`,
		"if _raw.status == 200:",
		"elif _raw.status == 404:",
		"raise APIError(status=_raw.status, headers=_raw.headers, body=_raw.body, data=_data, decode_error=_decode_error)",
		"Pet.from_dict(_client.decode_json(_raw))",
	} {
		if !strings.Contains(ops, want) {
			t.Fatalf("operations.py missing %q:\n%s", want, ops)
		}
	}

	initPy := string(pyFileByPath(t, res, "petapi/__init__.py").Content)
	for _, want := range []string{"__all__ = [", `"Client"`, `"env_bearer_auth"`, `"get_pet"`, `"Pet"`, `"PetUnion"`} {
		if !strings.Contains(initPy, want) {
			t.Fatalf("__init__.py missing %q:\n%s", want, initPy)
		}
	}

	pyproject := string(pyFileByPath(t, res, "pyproject.toml").Content)
	if !strings.Contains(pyproject, `requires-python = ">=3.11"`) || !strings.Contains(pyproject, "dependencies = []") {
		t.Fatalf("pyproject.toml unexpected:\n%s", pyproject)
	}

	verifyPy := string(pyFileByPath(t, res, "verify.py").Content)
	if !strings.Contains(verifyPy, "GOREQUEST_VERIFY_BASE_URL") || !strings.Contains(verifyPy, "return 2") {
		t.Fatalf("verify.py must require explicit base URL:\n%s", verifyPy)
	}

	manifest := string(pyFileByPath(t, res, ManifestName).Content)
	if !strings.Contains(manifest, `"language": "python"`) ||
		!strings.Contains(manifest, `"templateVersion": "py/1"`) ||
		!strings.Contains(manifest, `"generatorVersion": "sdkgen/2"`) {
		t.Fatalf("manifest missing python metadata:\n%s", manifest)
	}

	// Alias "py" produces byte-identical output.
	aliasOpts := pyOptions(t)
	aliasOpts.Language = "py"
	second, err := Generate([]byte(richSpec), aliasOpts)
	if err != nil {
		t.Fatalf("Generate(py): %v", err)
	}
	if len(res.Files) != len(second.Files) {
		t.Fatalf("file count differs: %d vs %d", len(res.Files), len(second.Files))
	}
	for i := range res.Files {
		if res.Files[i].RelPath != second.Files[i].RelPath || !bytes.Equal(res.Files[i].Content, second.Files[i].Content) {
			t.Fatalf("Python output %s is not deterministic", res.Files[i].RelPath)
		}
	}
}

func TestPythonPackageNameRejectsUnsafeKeywords(t *testing.T) {
	for _, pkg := range []string{"class", "from", "async", "lambda", "None", "True", "__init__", "__main__", "__pycache__", "con", "NUL"} {
		opts := pyOptions(t)
		opts.PackageName = pkg
		if _, err := Generate([]byte(petSpec), opts); err == nil {
			t.Fatalf("expected error for unsafe Python package name %q", pkg)
		}
	}
}

func TestPythonTypedAdditionalPropertiesSupported(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal([]byte(richSpec), &spec); err != nil {
		t.Fatal(err)
	}
	schemas := spec["components"].(map[string]any)["schemas"].(map[string]any)
	schemas["Pet"].(map[string]any)["additionalProperties"] = map[string]any{"type": "integer"}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Generate(raw, pyOptions(t))
	if err != nil {
		t.Fatalf("Python backend should support typed additionalProperties: %v", err)
	}
	models := string(pyFileByPath(t, res, "petapi/models.py").Content)
	for _, want := range []string{
		"additional_properties: dict[str, int] = field(default_factory=dict)",
		"_decode_int",
		"_encode_int",
		" collides with declared field",
	} {
		if !strings.Contains(models, want) {
			t.Fatalf("models.py missing %q:\n%s", want, models)
		}
	}
}

func TestPythonModelOrderingAvoidsForwardRefNameError(t *testing.T) {
	spec := `{
  "openapi": "3.1.2",
  "info": {"title": "Order", "version": "1.0.0"},
  "components": {
    "schemas": {
      "AAAUnion": {
        "oneOf": [
          {"$ref": "#/components/schemas/ZZZCat"},
          {"$ref": "#/components/schemas/ZZZDog"}
        ],
        "discriminator": {"propertyName": "kind", "mapping": {"cat": "#/components/schemas/ZZZCat", "dog": "#/components/schemas/ZZZDog"}}
      },
      "AAAOuterAlias": {"type": "array", "items": {"$ref": "#/components/schemas/ZZZInnerAlias"}},
      "ZZZInnerAlias": {"type": "array", "items": {"$ref": "#/components/schemas/ZZZCat"}},
      "ZZZCat": {"type": "object", "required": ["kind"], "properties": {"kind": {"type": "string", "enum": ["cat"]}}},
      "ZZZDog": {"type": "object", "required": ["kind"], "properties": {"kind": {"type": "string", "enum": ["dog"]}}}
    }
  },
  "paths": {
    "/items": {
      "post": {
        "operationId": "createItem",
        "requestBody": {"required": true, "content": {"application/json": {"schema": {"$ref": "#/components/schemas/AAAUnion"}}}},
        "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/AAAOuterAlias"}}}}}
      }
    }
  }
}`
	res, err := Generate([]byte(spec), pyOptions(t))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	models := string(pyFileByPath(t, res, "petapi/models.py").Content)
	catIdx := strings.Index(models, "class ZZZCat:")
	dogIdx := strings.Index(models, "class ZZZDog:")
	unionIdx := strings.Index(models, "AAAUnion: TypeAlias = Union[ZZZCat, ZZZDog]")
	innerIdx := strings.Index(models, "ZZZInnerAlias: TypeAlias = list[ZZZCat]")
	outerIdx := strings.Index(models, "AAAOuterAlias: TypeAlias = list[ZZZInnerAlias]")
	for name, idx := range map[string]int{
		"ZZZCat": catIdx, "ZZZDog": dogIdx, "AAAUnion": unionIdx,
		"ZZZInnerAlias": innerIdx, "AAAOuterAlias": outerIdx,
	} {
		if idx < 0 {
			t.Fatalf("models.py missing %s:\n%s", name, models)
		}
	}
	if !(catIdx < unionIdx && dogIdx < unionIdx) {
		t.Fatalf("union TypeAlias emitted before variant classes:\n%s", models)
	}
	if !(catIdx < innerIdx && innerIdx < outerIdx) {
		t.Fatalf("alias dependencies not topologically ordered:\n%s", models)
	}
}

func TestPythonNonASCIIAndInjectionQuoting(t *testing.T) {
	spec := `{
  "openapi": "3.1.2",
  "info": {"title": "中文 \"API\" \\ 测试\n__import__('os').system('x')", "version": "1.0.0"},
  "components": {
    "schemas": {
      "SafeModel": {
        "type": "object",
        "description": "line1\n__import__('os').system('evil')\n\"\"\"",
        "properties": {
          "编号": {"type": "string", "description": "id\u2028exec('x')"},
          "名称": {"type": "string"},
          "foo-bar": {"type": "string"},
          "foo_bar": {"type": "string"},
          "json": {"type": "string"},
          "a\"b\\c\nd": {"type": "string"}
        }
      },
      "TagA": {
        "type": "object",
        "required": ["{__import__('os').system('bad')}"],
        "properties": {"{__import__('os').system('bad')}": {"type": "string", "enum": ["a\"\"\"b"]}}
      },
      "TagUnion": {
        "oneOf": [{"$ref": "#/components/schemas/TagA"}],
        "discriminator": {"propertyName": "{__import__('os').system('bad')}", "mapping": {"a\"\"\"b": "#/components/schemas/TagA"}}
      }
    }
  },
  "paths": {
    "/资源/{编号}": {
      "post": {
        "operationId": "create资源",
        "summary": "s1\nprint('injected')",
        "parameters": [
          {"name": "编号", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "json", "in": "query", "schema": {"type": "string"}}
        ],
        "requestBody": {"required": true, "content": {"application/json": {"schema": {"$ref": "#/components/schemas/SafeModel"}}}},
        "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/TagUnion"}}}}}
      }
    }
  }
}`
	res, err := Generate([]byte(spec), pyOptions(t))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	models := string(pyFileByPath(t, res, "petapi/models.py").Content)
	ops := string(pyFileByPath(t, res, "petapi/operations.py").Content)

	// Distinct wire JSON keys must survive identifier normalization.
	for _, want := range []string{
		`"编号"`, `"名称"`, `"foo-bar"`, `"foo_bar"`, `"json"`, `"a\"b\\c\nd"`,
		`"a\"\"\"b"`,
	} {
		if !strings.Contains(models, want) {
			t.Fatalf("models.py lost quoted key/value %s:\n%s", want, models)
		}
	}
	// Spec text with `{...}` must never enter a Python f-string.
	for _, src := range []string{models, ops} {
		for _, line := range strings.Split(src, "\n") {
			if strings.Contains(line, "__import__") && strings.Contains(line, "raise ValueError(f") {
				t.Fatalf("discriminator text interpolated into f-string: %s", line)
			}
			if strings.Contains(line, `print('injected')`) || strings.Contains(line, `exec('x')`) {
				if !strings.HasPrefix(strings.TrimSpace(line), "#") {
					t.Fatalf("spec description escaped comment line: %s", line)
				}
			}
		}
	}
	if strings.Contains(ops, "    json:") {
		t.Fatalf("parameter named json must be escaped to avoid shadowing module json:\n%s", ops)
	}
	if !strings.Contains(ops, "    json_:") {
		t.Fatalf("expected escaped json_ parameter in operations.py:\n%s", ops)
	}
	// Every generated class/def identifier in Python files must be pure ASCII.
	asciiIdent := regexp.MustCompile(`^(?:class|def)\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	for _, f := range res.Files {
		if !strings.HasSuffix(f.RelPath, ".py") {
			continue
		}
		for _, line := range strings.Split(string(f.Content), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "class ") || strings.HasPrefix(trimmed, "def ") {
				if !asciiIdent.MatchString(trimmed) {
					t.Fatalf("%s has non-ASCII or invalid Python definition: %q", f.RelPath, trimmed)
				}
			}
		}
	}
	// No unescaped spec injection lines anywhere in generated Python files.
	for _, f := range res.Files {
		if !strings.HasSuffix(f.RelPath, ".py") {
			continue
		}
		for _, line := range strings.Split(string(f.Content), "\n") {
			tLine := strings.TrimSpace(line)
			if strings.HasPrefix(tLine, "__import__") || strings.HasPrefix(tLine, `"""`) && strings.Contains(tLine, "line1") {
				t.Fatalf("%s contains unescaped spec code line: %q", f.RelPath, line)
			}
		}
	}
}

func TestPythonSecretsNotEmbedded(t *testing.T) {
	const fakeSecret = "sk-test-FAKE-abcdef"
	spec := strings.Replace(petSpec, "宠物 API", fakeSecret, 1)
	spec = strings.Replace(spec, `"summary": "Get a pet"`, `"summary": "`+fakeSecret+`"`, 1)
	opts := testOptions(t)
	opts.Language = LanguagePython
	res, err := Generate([]byte(spec), opts)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, f := range res.Files {
		if bytes.Contains(f.Content, []byte(fakeSecret)) {
			t.Fatalf("generated file %q contains the fake secret", f.RelPath)
		}
	}
}

func TestPythonCrossLanguageManifestConflict(t *testing.T) {
	goOpts := richOptions(t)
	goPlan, err := Preview([]byte(richSpec), goOpts)
	if err != nil {
		t.Fatalf("Preview Go: %v", err)
	}
	if _, err := Apply(goPlan); err != nil {
		t.Fatalf("Apply Go: %v", err)
	}

	pyIntoGo := goOpts
	pyIntoGo.Language = LanguagePython
	if _, err := Preview([]byte(richSpec), pyIntoGo); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected Go->Python conflict, got %v", err)
	}

	tsOpts := richOptions(t)
	tsOpts.Language = LanguageTypeScript
	tsPlan, err := Preview([]byte(richSpec), tsOpts)
	if err != nil {
		t.Fatalf("Preview TS: %v", err)
	}
	if _, err := Apply(tsPlan); err != nil {
		t.Fatalf("Apply TS: %v", err)
	}
	pyIntoTS := tsOpts
	pyIntoTS.Language = LanguagePython
	if _, err := Preview([]byte(richSpec), pyIntoTS); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected TS->Python conflict, got %v", err)
	}

	pyOpts := pyOptions(t)
	pyPlan, err := Preview([]byte(richSpec), pyOpts)
	if err != nil {
		t.Fatalf("Preview Python: %v", err)
	}
	if _, err := Apply(pyPlan); err != nil {
		t.Fatalf("Apply Python: %v", err)
	}
	// Re-preview Python SDK: all actions unchanged.
	rePlan, err := Preview([]byte(richSpec), pyOpts)
	if err != nil {
		t.Fatalf("Re-preview Python: %v", err)
	}
	for _, action := range rePlan.Actions {
		if action.Kind != ActionUnchanged {
			t.Fatalf("expected unchanged on repeat Python generation, got %+v", action)
		}
	}

	// Go and TS into Python directory must both be refused.
	goIntoPy := pyOpts
	goIntoPy.Language = LanguageGo
	if _, err := Preview([]byte(richSpec), goIntoPy); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected Python->Go conflict, got %v", err)
	}
	tsIntoPy := pyOpts
	tsIntoPy.Language = LanguageTypeScript
	if _, err := Preview([]byte(richSpec), tsIntoPy); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected Python->TS conflict, got %v", err)
	}

	// Previous Go and TS SDKs remain intact.
	if _, err := os.Stat(filepath.Join(goOpts.TargetDir, "client.go")); err != nil {
		t.Fatalf("Go SDK disappeared: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tsOpts.TargetDir, "client.ts")); err != nil {
		t.Fatalf("TS SDK disappeared: %v", err)
	}

	// Incompatible Python template version manifest is rejected.
	badOpts := pyOptions(t)
	if err := os.MkdirAll(badOpts.TargetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := `{"generatorVersion":"sdkgen/2","templateVersion":"py/0","language":"python","specDigest":"x","packageName":"petapi","modulePath":"example.com/petapi","files":[]}`
	if err := os.WriteFile(filepath.Join(badOpts.TargetDir, ManifestName), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview([]byte(richSpec), badOpts); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for py/0, got %v", err)
	}
}

func TestPythonUnsupportedAndDiagnostics(t *testing.T) {
	spec := `{
  "openapi": "3.1.2",
  "info": {"title": "Diag", "version": "1.0.0"},
  "paths": {
    "/ok": {
      "get": {
        "operationId": "ok",
        "responses": {
          "200": {"description": "text", "content": {"text/plain": {"schema": {"type": "string"}}}},
          "201": {"description": "multi", "content": {"application/json": {"schema": {"type": "object"}}, "application/merge-patch+json": {"schema": {"type": "object"}}}}
        }
      }
    },
    "/upload": {
      "post": {
        "operationId": "upload",
        "requestBody": {"content": {"multipart/form-data": {"schema": {"type": "object"}}}},
        "responses": {"200": {"description": "ok"}}
      }
    }
  }
}`
	if _, err := Generate([]byte(spec), pyOptions(t)); !errors.Is(err, ErrUnsupportedOperations) {
		t.Fatalf("expected ErrUnsupportedOperations, got %v", err)
	}
	opts := pyOptions(t)
	opts.IncludeUnsupported = true
	res, err := Generate([]byte(spec), opts)
	if err != nil {
		t.Fatalf("Generate subset: %v", err)
	}
	if len(res.Unsupported) != 1 || !strings.Contains(res.Unsupported[0].Reason, "multipart") {
		t.Fatalf("unexpected unsupported list: %+v", res.Unsupported)
	}
	codes := map[string]bool{}
	for _, d := range res.Diagnostics {
		codes[d.Code] = true
	}
	for _, want := range []string{"sdk-operation-skipped", "sdk-response-untyped", "sdk-response-media"} {
		if !codes[want] {
			t.Fatalf("missing diagnostic %q in %+v", want, res.Diagnostics)
		}
	}
	readme := string(pyFileByPath(t, res, "README.md").Content)
	if !strings.Contains(readme, "Not generated") || !strings.Contains(readme, "Diagnostics") {
		t.Fatalf("README missing unsupported/diagnostics sections:\n%s", readme)
	}
}

func TestPythonQueryAndRequestParityContract(t *testing.T) {
	spec := `{
  "openapi": "3.1.2",
  "info": {"title": "Parity", "version": "1.0.0"},
  "paths": {
    "/items/{ids}": {
      "post": {
        "operationId": "syncItems",
        "parameters": [
          {"name": "ids", "in": "path", "required": true, "schema": {"type": "array", "items": {"type": "integer"}}},
          {"name": "rep", "in": "query", "schema": {"type": "array", "items": {"type": "string"}}},
          {"name": "csv", "in": "query", "explode": false, "schema": {"type": "array", "items": {"type": "string"}}},
          {"name": "sp", "in": "query", "style": "spaceDelimited", "explode": false, "schema": {"type": "array", "items": {"type": "string"}}},
          {"name": "pp", "in": "query", "style": "pipeDelimited", "explode": false, "schema": {"type": "array", "items": {"type": "string"}}},
          {"name": "flag", "in": "query", "schema": {"type": "boolean"}},
          {"name": "X-Flags", "in": "header", "schema": {"type": "array", "items": {"type": "boolean"}}}
        ],
        "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {"ok": {"type": "boolean"}}}}}},
        "responses": {
          "404": {"description": "not found", "content": {"application/json": {"schema": {"type": "object"}}}},
          "4XX": {"description": "client err", "content": {"application/json": {"schema": {"type": "object"}}}},
          "default": {"description": "fallback", "content": {"application/json": {"schema": {"type": "object"}}}}
        }
      }
    }
  }
}`
	res, err := Generate([]byte(spec), pyOptions(t))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	ops := string(pyFileByPath(t, res, "petapi/operations.py").Content)
	for _, want := range []string{
		`_path_values["ids"] = ",".join(encode_path_value(_format_scalar("int", _item, "ids")) for _item in ids)`,
		`for _item in rep:`,
		`_query.append(("csv", ",".join(_format_scalar("str", _item, "csv") for _item in csv)))`,
		`_query.append(("sp", " ".join(_format_scalar("str", _item, "sp") for _item in sp)))`,
		`_query.append(("pp", "|".join(_format_scalar("str", _item, "pp") for _item in pp)))`,
		`_query.append(("flag", _format_scalar("bool", flag, "flag")))`,
		`_headers.append(("X-Flags", ",".join(_format_scalar("bool", _item, "X-Flags") for _item in x_flags)))`,
		"raw_body: str | bytes | None = None",
		`raise SDKError("body is required")`,
	} {
		if !strings.Contains(ops, want) {
			t.Fatalf("operations.py missing %q:\n%s", want, ops)
		}
	}
	// Verify decode precedence: exact status -> class range -> default.
	decodeStart := strings.Index(ops, "def _decode_sync_items(")
	if decodeStart < 0 {
		t.Fatalf("operations.py missing _decode_sync_items helper:\n%s", ops)
	}
	decodePart := ops[decodeStart:]
	exactIdx := strings.Index(decodePart, "if _raw.status == 404:")
	rangeIdx := strings.Index(decodePart, "elif _raw.status // 100 == 4:")
	defaultIdx := strings.Index(decodePart, "    else:")
	if !(exactIdx >= 0 && exactIdx < rangeIdx && rangeIdx < defaultIdx) {
		t.Fatalf("status decode precedence wrong:\n%s", decodePart)
	}

	// Verify the safe set matches Go's net/url.PathEscape for every ASCII byte.
	var safe strings.Builder
	for b := 0; b <= 0x7f; b++ {
		s := string(rune(b))
		if url.PathEscape(s) == s {
			ch := byte(b)
			if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
				safe.WriteByte(ch)
			}
		}
	}
	const pySafe = "-_.~$&+:=@"
	for i := 0; i < safe.Len(); i++ {
		if !strings.ContainsRune(pySafe, rune(safe.String()[i])) {
			t.Fatalf("pySafe missing Go PathEscape safe char %q (go safe=%q)", safe.String()[i], safe.String())
		}
	}
	for _, r := range pySafe {
		if url.PathEscape(string(r)) != string(r) {
			t.Fatalf("pySafe includes %q which Go PathEscape escapes to %q", r, url.PathEscape(string(r)))
		}
	}
}
