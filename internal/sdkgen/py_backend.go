package sdkgen

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// pyKeywords contains Python 3.11+ hard keywords (case-sensitive).
var pyKeywords = map[string]bool{
	"False": true, "None": true, "True": true,
	"and": true, "as": true, "assert": true, "async": true, "await": true,
	"break": true, "class": true, "continue": true, "def": true, "del": true,
	"elif": true, "else": true, "except": true, "finally": true, "for": true,
	"from": true, "global": true, "if": true, "import": true, "in": true,
	"is": true, "lambda": true, "nonlocal": true, "not": true, "or": true,
	"pass": true, "raise": true, "return": true, "try": true, "while": true,
	"with": true, "yield": true,
}

// pyReservedModuleNames are package directory names that break Python imports
// or conflict with reserved device names on Windows.
var pyReservedModuleNames = map[string]bool{
	"__init__": true, "__main__": true, "__pycache__": true,
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// pyReservedTypeNames are public module-level symbols exported from the
// generated package; models avoid colliding with them.
var pyReservedTypeNames = map[string]bool{
	"Client": true, "Request": true, "RawResponse": true, "AuthHook": true,
	"SDKError": true, "APIError": true, "RequestTimeoutError": true,
	"ResponseTooLargeError": true, "UNSET": true, "_UnsetType": true,
	"DEFAULT_TIMEOUT_SECONDS": true, "DEFAULT_MAX_RESPONSE_BYTES": true,
	"encode_path_value": true, "render_path": true,
	"env_bearer_auth": true, "env_header_auth": true,
	"Any": true, "Callable": true, "Enum": true, "IntEnum": true,
	"StrEnum": true, "TypeAlias": true, "Union": true,
}

// pyReservedOpNames are public symbols an operation function must not shadow.
var pyReservedOpNames = map[string]bool{
	"client": true, "request": true, "raw_response": true, "auth_hook": true,
	"sdk_error": true, "api_error": true, "request_timeout_error": true,
	"response_too_large_error": true, "unset": true,
	"encode_path_value": true, "render_path": true,
	"env_bearer_auth": true, "env_header_auth": true,
}

// pyReservedFieldNames are dataclass attributes/methods that declared JSON
// properties must not shadow.
var pyReservedFieldNames = map[string]bool{
	"additional_properties": true, "to_dict": true, "from_dict": true,
	"validate": true, "self": true, "cls": true,
}

// pyReservedParamNames are operation keyword-argument names that would collide
// with control arguments or builtins used in signatures/annotations.
var pyReservedParamNames = map[string]bool{
	"client": true, "body": true, "raw_body": true, "timeout": true,
	"json": true, "self": true, "cls": true,
	"str": true, "int": true, "float": true, "bool": true,
	"list": true, "dict": true, "bytes": true, "tuple": true,
	"set": true, "frozenset": true, "object": true, "type": true,
	"isinstance": true, "issubclass": true, "len": true, "any": true, "all": true,
}

// pyModelMeta records the Python identifiers assigned to one intermediate model.
type pyModelMeta struct {
	Model      *Model
	ClassName  string
	HelperSlug string
	FieldNames map[string]string // JSON property name -> Python field name
}

// pyOpMeta records the Python identifiers assigned to one operation.
type pyOpMeta struct {
	Op          Operation
	FuncName    string
	ResultClass string
	ParamNames  []string
}

type pyContext struct {
	pkg         string
	distName    string
	models      map[string]*pyModelMeta // IR model name -> meta
	modelList   []*pyModelMeta          // deterministic order (classes first, then aliases/unions topo-sorted)
	ops         []pyOpMeta
	usedExports map[string]bool
}

// renderPythonFiles renders the complete Python 3.11+ standard-library SDK.
func renderPythonFiles(opts Options, doc *specDoc, ops []Operation, unsupported []UnsupportedOperation, diags []Diagnostic, specDigest string, comp *typeCompiler) ([]File, error) {
	if err := validatePythonPackageName(opts.PackageName); err != nil {
		return nil, err
	}
	ctx := buildPyContext(opts, ops, comp)
	pkg := ctx.pkg

	files := []File{
		newFile(pkg+"/errors.py", []byte(renderPyErrors(doc, specDigest)), "source"),
		newFile(pkg+"/client.py", []byte(renderPyClient(doc, specDigest)), "source"),
		newFile(pkg+"/models.py", []byte(renderPyModels(ctx, doc, specDigest)), "source"),
		newFile(pkg+"/operations.py", []byte(renderPyOperations(ctx, doc, specDigest)), "source"),
		newFile(pkg+"/__init__.py", []byte(renderPyInit(ctx, doc, specDigest)), "source"),
		newFile("pyproject.toml", []byte(renderPyProject(ctx)), "module"),
		newFile("verify.py", []byte(renderPyVerify(ctx)), "config"),
		newFile("README.md", []byte(renderPyReadme(ctx, opts, doc, unsupported, diags)), "readme"),
	}
	return files, nil
}

// validatePythonPackageName checks that opts.PackageName is safe and valid as
// a Python package directory name.
func validatePythonPackageName(name string) error {
	for _, r := range name {
		if r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') {
			return fmt.Errorf("sdkgen: Python package name %q must be an ASCII identifier", name)
		}
	}
	if pyKeywords[name] {
		return fmt.Errorf("sdkgen: Python package name %q is a Python keyword", name)
	}
	if pyReservedModuleNames[strings.ToLower(name)] {
		return fmt.Errorf("sdkgen: Python package name %q is reserved", name)
	}
	return nil
}

func pyDistName(pkg string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(pkg) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_.")
	if out == "" {
		return "generated-sdk"
	}
	return out
}

func buildPyContext(opts Options, ops []Operation, comp *typeCompiler) *pyContext {
	ctx := &pyContext{
		pkg:         opts.PackageName,
		distName:    pyDistName(opts.PackageName),
		models:      map[string]*pyModelMeta{},
		usedExports: map[string]bool{},
	}
	for name := range pyReservedTypeNames {
		ctx.usedExports[strings.ToLower(name)] = true
	}

	// Assign unique ASCII class names and helper slugs for all models.
	sorted := comp.sortedModels()
	usedHelpers := map[string]bool{}
	for _, m := range sorted {
		base := pyClassName(m.Name)
		name := base
		if pyReservedTypeNames[name] || pyKeywords[name] {
			name += "Model"
		}
		for n := 2; ctx.usedExports[strings.ToLower(name)]; n++ {
			name = base + strconv.Itoa(n)
		}
		ctx.usedExports[strings.ToLower(name)] = true

		slugBase := pySnake(name, "model")
		slug := slugBase
		for n := 2; usedHelpers[slug]; n++ {
			slug = slugBase + "_" + strconv.Itoa(n)
		}
		usedHelpers[slug] = true

		fieldNames := assignPyFieldNames(m.Properties)
		meta := &pyModelMeta{
			Model:      m,
			ClassName:  name,
			HelperSlug: slug,
			FieldNames: fieldNames,
		}
		ctx.models[m.Name] = meta
	}

	// Order models: all classes (objects/enums) first in sorted order so
	// `from __future__ import annotations` defers every field annotation;
	// then aliases/unions topologically ordered so runtime TypeAlias
	// assignments never hit NameError.
	var classes []*pyModelMeta
	var aliases []*pyModelMeta
	for _, m := range sorted {
		meta := ctx.models[m.Name]
		if m.Kind == ModelObject || m.Kind == ModelEnum {
			classes = append(classes, meta)
		} else {
			aliases = append(aliases, meta)
		}
	}
	sort.SliceStable(classes, func(i, j int) bool { return classes[i].ClassName < classes[j].ClassName })
	orderedAliases := topoSortPyAliases(aliases, ctx.models)
	ctx.modelList = append(classes, orderedAliases...)

	// Assign unique operation function names and result class names.
	usedOpFuncs := map[string]bool{}
	for name := range pyReservedOpNames {
		usedOpFuncs[strings.ToLower(name)] = true
	}
	for _, op := range ops {
		baseFn := pySnake(op.GoName, "op")
		if pyReservedOpNames[baseFn] || pyKeywords[baseFn] {
			baseFn += "_op"
		}
		fn := baseFn
		for n := 2; usedOpFuncs[strings.ToLower(fn)] || ctx.usedExports[strings.ToLower(fn)]; n++ {
			fn = baseFn + "_" + strconv.Itoa(n)
		}
		usedOpFuncs[strings.ToLower(fn)] = true
		ctx.usedExports[strings.ToLower(fn)] = true

		baseRes := pyClassName(op.GoName) + "Result"
		resClass := baseRes
		for n := 2; ctx.usedExports[strings.ToLower(resClass)]; n++ {
			resClass = baseRes + strconv.Itoa(n)
		}
		ctx.usedExports[strings.ToLower(resClass)] = true

		ctx.ops = append(ctx.ops, pyOpMeta{
			Op:          op,
			FuncName:    fn,
			ResultClass: resClass,
			ParamNames:  assignPyParamNames(op.paramsList),
		})
	}
	return ctx
}

// topoSortPyAliases orders alias/union models so dependencies appear before
// dependents, breaking ties alphabetically by Python class name. Any cycle
// members are appended alphabetically at the end and rendered with forward refs.
func topoSortPyAliases(aliases []*pyModelMeta, byIR map[string]*pyModelMeta) []*pyModelMeta {
	sort.SliceStable(aliases, func(i, j int) bool { return aliases[i].ClassName < aliases[j].ClassName })
	inSet := map[string]*pyModelMeta{}
	for _, a := range aliases {
		inSet[a.Model.Name] = a
	}
	deps := map[string]map[string]bool{}
	for _, a := range aliases {
		d := map[string]bool{}
		collectPyAliasDeps(a.Model, inSet, byIR, d)
		delete(d, a.Model.Name)
		deps[a.Model.Name] = d
	}

	emitted := map[string]bool{}
	var out []*pyModelMeta
	for len(out) < len(aliases) {
		progressed := false
		for _, a := range aliases {
			if emitted[a.Model.Name] {
				continue
			}
			ready := true
			for dep := range deps[a.Model.Name] {
				if !emitted[dep] {
					ready = false
					break
				}
			}
			if ready {
				emitted[a.Model.Name] = true
				out = append(out, a)
				progressed = true
				break
			}
		}
		if !progressed {
			// Cycle: emit remaining in deterministic alphabetical order.
			for _, a := range aliases {
				if !emitted[a.Model.Name] {
					emitted[a.Model.Name] = true
					out = append(out, a)
				}
			}
		}
	}
	return out
}

func collectPyAliasDeps(m *Model, aliasSet, byIR map[string]*pyModelMeta, out map[string]bool) {
	switch m.Kind {
	case ModelAlias:
		collectPyTypeAliasDeps(m.Alias, aliasSet, out)
	case ModelUnion:
		for _, v := range m.Variants {
			if _, ok := aliasSet[v.Model]; ok {
				out[v.Model] = true
			}
		}
	}
	_ = byIR
}

func collectPyTypeAliasDeps(t *Type, aliasSet map[string]*pyModelMeta, out map[string]bool) {
	if t == nil {
		return
	}
	switch t.Kind {
	case TypeModel:
		if _, ok := aliasSet[t.Ref]; ok {
			out[t.Ref] = true
		}
	case TypeArray:
		collectPyTypeAliasDeps(t.Items, aliasSet, out)
	case TypeMap:
		collectPyTypeAliasDeps(t.MapValue, aliasSet, out)
	}
}

func pyHeader(docVersion, specDigest string) string {
	return "# Code generated by GoRequest sdkgen; DO NOT EDIT.\n" +
		"# generator: " + GeneratorVersion + "\n" +
		"# template: " + TemplateVersionPython + "\n" +
		"# spec: OpenAPI " + docVersion + "\n" +
		"# spec-sha256: " + specDigest + "\n"
}

func renderPyErrors(doc *specDoc, specDigest string) string {
	return pyHeader(doc.OpenAPI, specDigest) + `
from __future__ import annotations

from typing import Any


class SDKError(Exception):
    """Base exception for generated SDK errors."""


class APIError(SDKError):
    """Non-2xx HTTP response preserving status, headers, bounded body and decoded data."""

    def __init__(
        self,
        status: int,
        headers: tuple[tuple[str, str], ...],
        body: bytes,
        data: Any = None,
        decode_error: str | None = None,
    ) -> None:
        super().__init__(f"HTTP {status}")
        self.status = status
        self.headers = headers
        self.body = body
        self.data = data
        self.decode_error = decode_error

    def header(self, name: str) -> str | None:
        lower = name.lower()
        for key, value in self.headers:
            if key.lower() == lower:
                return value
        return None

    def header_values(self, name: str) -> list[str]:
        lower = name.lower()
        return [value for key, value in self.headers if key.lower() == lower]


class RequestTimeoutError(SDKError):
    """Raised when the configured request timeout elapses."""

    def __init__(self, timeout: float) -> None:
        super().__init__(f"request timed out after {timeout} s")
        self.timeout = timeout


class ResponseTooLargeError(SDKError):
    """Raised when a response body exceeds max_response_bytes."""

    def __init__(self, max_bytes: int) -> None:
        super().__init__(f"response body exceeds {max_bytes} bytes")
        self.max_bytes = max_bytes
`
}

func renderPyClient(doc *specDoc, specDigest string) string {
	return pyHeader(doc.OpenAPI, specDigest) + `
from __future__ import annotations

from dataclasses import dataclass
from enum import Enum
import http.client
import json
import math
import os
import re
import ssl
import time
from typing import Any, Callable
import urllib.parse

from .errors import APIError, RequestTimeoutError, ResponseTooLargeError, SDKError

DEFAULT_TIMEOUT_SECONDS = 30.0
DEFAULT_MAX_RESPONSE_BYTES = 8 * 1024 * 1024
_READ_CHUNK_BYTES = 65536
_PATH_SAFE_CHARS = "-_.~$&+:=@"
_HEADER_TOKEN_RE = re.compile(r"\A[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+\Z")
_PATH_PARAM_RE = re.compile(r"\{([^{}]+)\}")


@dataclass
class Request:
    """Mutable request envelope passed to the caller's auth hook."""

    method: str
    url: str
    headers: list[tuple[str, str]]
    body: bytes | None = None

    def set_header(self, name: str, value: str) -> None:
        _validate_header(name, value)
        lower = name.lower()
        self.headers = [(k, v) for k, v in self.headers if k.lower() != lower]
        self.headers.append((name, value))

    def add_header(self, name: str, value: str) -> None:
        _validate_header(name, value)
        self.headers.append((name, value))


AuthHook = Callable[[Request], None]


@dataclass(frozen=True, kw_only=True)
class RawResponse:
    """Bounded HTTP response returned by Client.request."""

    status: int
    headers: tuple[tuple[str, str], ...]
    body: bytes

    def header(self, name: str) -> str | None:
        lower = name.lower()
        for key, value in self.headers:
            if key.lower() == lower:
                return value
        return None

    def header_values(self, name: str) -> list[str]:
        lower = name.lower()
        return [value for key, value in self.headers if key.lower() == lower]


def env_bearer_auth(env_name: str = "API_TOKEN") -> AuthHook:
    """Bind a Bearer token from an environment variable at request time."""

    def _apply(req: Request) -> None:
        token = os.environ.get(env_name, "")
        if token == "":
            raise SDKError(f"environment variable {env_name!r} is not set")
        req.set_header("Authorization", "Bearer " + token)

    return _apply


def env_header_auth(header_name: str, env_name: str, prefix: str = "") -> AuthHook:
    """Bind a credential header from an environment variable at request time."""
    _validate_header(header_name, prefix)

    def _apply(req: Request) -> None:
        value = os.environ.get(env_name, "")
        if value == "":
            raise SDKError(f"environment variable {env_name!r} is not set")
        req.set_header(header_name, prefix + value)

    return _apply


def encode_path_value(value: str) -> str:
    """Percent-encode one path parameter to match Go's net/url.PathEscape."""
    return urllib.parse.quote(value, safe=_PATH_SAFE_CHARS)


def render_path(template: str, values: dict[str, str]) -> str:
    """Substitute already-encoded {name} path parameters in a single pass."""
    return _PATH_PARAM_RE.sub(lambda m: values[m.group(1)] if m.group(1) in values else m.group(0), template)


def _format_scalar(kind: str, value: Any, name: str) -> str:
    if isinstance(value, Enum):
        value = value.value
    if kind == "bool":
        if not isinstance(value, bool):
            raise SDKError(f"parameter {name!r} must be a bool")
        return "true" if value else "false"
    if kind == "int":
        if isinstance(value, bool) or not isinstance(value, int):
            raise SDKError(f"parameter {name!r} must be an int")
        return str(value)
    if kind == "float":
        if isinstance(value, bool) or not isinstance(value, (int, float)):
            raise SDKError(f"parameter {name!r} must be a number")
        if isinstance(value, float):
            if not math.isfinite(value):
                raise SDKError(f"parameter {name!r} must be finite")
            if value.is_integer() and abs(value) < 1e16:
                return str(int(value))
        return str(value)
    if not isinstance(value, str):
        raise SDKError(f"parameter {name!r} must be a str")
    return value


def _reject_json_constant(token: str) -> Any:
    raise SDKError(f"non-standard JSON constant {token!r} is not allowed")


def _validate_raw_json_body(raw_body: str | bytes) -> bytes:
    if isinstance(raw_body, bytes):
        try:
            text = raw_body.decode("utf-8")
        except UnicodeDecodeError as exc:
            raise SDKError("raw_body must be valid UTF-8 JSON") from exc
        data = raw_body
    elif isinstance(raw_body, str):
        text = raw_body
        data = raw_body.encode("utf-8")
    else:
        raise SDKError("raw_body must be str or bytes")
    try:
        json.loads(text, parse_constant=_reject_json_constant)
    except json.JSONDecodeError as exc:
        raise SDKError("raw_body is not valid JSON") from exc
    return data


def _validate_header(name: str, value: str) -> None:
    if not isinstance(name, str) or name == "" or _HEADER_TOKEN_RE.fullmatch(name) is None:
        raise SDKError(f"invalid header name: {name!r}")
    if not isinstance(value, str) or "\r" in value or "\n" in value or "\x00" in value:
        raise SDKError(f"invalid value for header {name!r}")


def _has_header(headers: list[tuple[str, str]], name: str) -> bool:
    lower = name.lower()
    return any(k.lower() == lower for k, _ in headers)


class Client:
    """Generated Python 3.11+ HTTP client using only the standard library.

    The client never retries, never follows redirects automatically (so callers
    see real statuses and credentials are not forwarded cross-origin), and
    enforces default TLS verification via ssl.create_default_context().
    """

    def __init__(
        self,
        base_url: str,
        *,
        auth: AuthHook | None = None,
        timeout: float = DEFAULT_TIMEOUT_SECONDS,
        max_response_bytes: int = DEFAULT_MAX_RESPONSE_BYTES,
        default_headers: dict[str, str] | list[tuple[str, str]] | None = None,
        user_agent: str | None = None,
        ssl_context: ssl.SSLContext | None = None,
    ) -> None:
        raw = base_url.strip()
        if raw == "":
            raise SDKError("base_url is required")
        if any(ch in raw for ch in ("\r", "\n", "\x00")):
            raise SDKError("base_url contains control characters")
        parsed = urllib.parse.urlsplit(raw)
        if parsed.scheme not in ("http", "https"):
            raise SDKError("base_url must use http or https")
        if not parsed.netloc or not parsed.hostname or any(ch.isspace() for ch in parsed.netloc):
            raise SDKError("base_url must include a valid host")
        try:
            _ = parsed.port
        except ValueError as exc:
            raise SDKError("base_url has an invalid port") from exc
        if parsed.username is not None or parsed.password is not None:
            raise SDKError("base_url must not embed credentials; supply auth hook instead")

        self.base_url = raw
        self._scheme = parsed.scheme
        self._host = parsed.hostname
        self._port = parsed.port
        self._base_path = parsed.path.rstrip("/")
        self._base_query = urllib.parse.parse_qsl(parsed.query, keep_blank_values=True)
        self.auth = auth
        self.timeout = (
            float(timeout)
            if isinstance(timeout, (int, float)) and not isinstance(timeout, bool) and math.isfinite(float(timeout)) and float(timeout) > 0
            else DEFAULT_TIMEOUT_SECONDS
        )
        self.max_response_bytes = (
            int(max_response_bytes)
            if isinstance(max_response_bytes, int) and not isinstance(max_response_bytes, bool) and max_response_bytes > 0
            else DEFAULT_MAX_RESPONSE_BYTES
        )
        self.user_agent = user_agent
        self._ssl_context = ssl_context

        defaults: list[tuple[str, str]] = []
        if isinstance(default_headers, dict):
            for k, v in default_headers.items():
                _validate_header(k, v)
                defaults.append((k, v))
        elif default_headers is not None:
            for k, v in default_headers:
                _validate_header(k, v)
                defaults.append((k, v))
        self.default_headers = defaults

    def request(
        self,
        *,
        method: str,
        path: str,
        query: list[tuple[str, str]] | None = None,
        headers: list[tuple[str, str]] | None = None,
        body: bytes | None = None,
        timeout: float | None = None,
    ) -> RawResponse:
        if not isinstance(method, str) or _HEADER_TOKEN_RE.fullmatch(method) is None:
            raise SDKError(f"invalid HTTP method: {method!r}")
        if "{" in path or "}" in path:
            raise SDKError(f"unresolved path template: {path}")
        if any(ch in path for ch in ("\r", "\n", "\x00")):
            raise SDKError("request path contains control characters")

        op_path = path if path.startswith("/") else "/" + path
        target = (self._base_path + op_path) or "/"
        all_query = list(self._base_query)
        if query:
            all_query.extend(query)
        if all_query:
            target += "?" + urllib.parse.urlencode(all_query, doseq=False)

        merged_headers = list(self.default_headers)
        for name, value in headers or []:
            _validate_header(name, value)
            lower = name.lower()
            merged_headers = [(k, v) for k, v in merged_headers if k.lower() != lower]
            merged_headers.append((name, value))
        if body is not None and not _has_header(merged_headers, "content-type"):
            merged_headers.append(("Content-Type", "application/json"))
        if self.user_agent and not _has_header(merged_headers, "user-agent"):
            _validate_header("User-Agent", self.user_agent)
            merged_headers.append(("User-Agent", self.user_agent))

        effective_timeout = self.timeout
        if timeout is not None:
            if isinstance(timeout, bool) or not isinstance(timeout, (int, float)) or not math.isfinite(float(timeout)) or float(timeout) <= 0:
                raise SDKError("timeout must be a positive finite number")
            effective_timeout = float(timeout)

        host_part = f"[{self._host}]" if ":" in self._host else self._host
        netloc = f"{host_part}:{self._port}" if self._port is not None else host_part
        envelope = Request(
            method=method,
            url=f"{self._scheme}://{netloc}{target}",
            headers=merged_headers,
            body=body,
        )
        if self.auth is not None:
            self.auth(envelope)
        for name, value in envelope.headers:
            _validate_header(name, value)

        deadline = time.monotonic() + effective_timeout
        conn: http.client.HTTPConnection
        if self._scheme == "https":
            ssl_ctx = self._ssl_context if self._ssl_context is not None else ssl.create_default_context()
            conn = http.client.HTTPSConnection(
                self._host,
                self._port,
                timeout=effective_timeout,
                context=ssl_ctx,
            )
        else:
            conn = http.client.HTTPConnection(
                self._host,
                self._port,
                timeout=effective_timeout,
            )
        try:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise RequestTimeoutError(effective_timeout)
            conn.timeout = remaining
            skip_accept_encoding = _has_header(envelope.headers, "accept-encoding")
            conn.putrequest(method, target, skip_accept_encoding=skip_accept_encoding)
            for name, value in envelope.headers:
                conn.putheader(name, value)
            if envelope.body is not None and not _has_header(envelope.headers, "content-length"):
                conn.putheader("Content-Length", str(len(envelope.body)))
            if envelope.body is not None:
                conn.endheaders(message_body=envelope.body)
            else:
                conn.endheaders()

            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise RequestTimeoutError(effective_timeout)
            if conn.sock is not None:
                conn.sock.settimeout(remaining)
            resp = conn.getresponse()

            chunks: list[bytes] = []
            total = 0
            while True:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise RequestTimeoutError(effective_timeout)
                if conn.sock is not None:
                    conn.sock.settimeout(remaining)
                to_read = min(_READ_CHUNK_BYTES, self.max_response_bytes + 1 - total)
                chunk = resp.read(to_read)
                if not chunk:
                    break
                total += len(chunk)
                if total > self.max_response_bytes:
                    raise ResponseTooLargeError(self.max_response_bytes)
                chunks.append(chunk)
            resp_headers = tuple(resp.getheaders())
            return RawResponse(status=resp.status, headers=resp_headers, body=b"".join(chunks))
        except TimeoutError as exc:
            raise RequestTimeoutError(effective_timeout) from exc
        finally:
            conn.close()

    def decode_json(self, raw: RawResponse) -> Any:
        if len(raw.body) == 0:
            raise SDKError("empty response body for a declared JSON response")
        try:
            text = raw.body.decode("utf-8")
        except UnicodeDecodeError as exc:
            raise SDKError("response body is not valid UTF-8") from exc
        try:
            return json.loads(text, parse_constant=_reject_json_constant)
        except json.JSONDecodeError as exc:
            raise SDKError(f"invalid JSON response: {exc.msg}") from exc
`
}

func renderPyModels(ctx *pyContext, doc *specDoc, specDigest string) string {
	var b strings.Builder
	b.WriteString(pyHeader(doc.OpenAPI, specDigest))
	b.WriteString(`
from __future__ import annotations

from dataclasses import dataclass, field
from enum import Enum, IntEnum, StrEnum
import math
from typing import Any, Callable, TypeAlias, Union


class _UnsetType:
    """Sentinel type distinguishing an absent JSON member from explicit null."""

    _instance: _UnsetType | None = None

    def __new__(cls) -> _UnsetType:
        if cls._instance is None:
            cls._instance = super().__new__(cls)
        return cls._instance

    def __repr__(self) -> str:
        return "UNSET"

    def __bool__(self) -> bool:
        return False


UNSET = _UnsetType()


def _decode_any(value: Any, ctx: str) -> Any:
    return value


def _encode_any(value: Any, ctx: str) -> Any:
    return value


def _decode_str(value: Any, ctx: str) -> str:
    if not isinstance(value, str):
        raise ValueError(f"{ctx}: expected string")
    return value


def _encode_str(value: Any, ctx: str) -> str:
    if not isinstance(value, str):
        raise ValueError(f"{ctx}: expected string")
    return value


def _decode_int(value: Any, ctx: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int):
        raise ValueError(f"{ctx}: expected integer")
    return value


def _encode_int(value: Any, ctx: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int):
        raise ValueError(f"{ctx}: expected integer")
    return value


def _decode_number(value: Any, ctx: str) -> int | float:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise ValueError(f"{ctx}: expected number")
    if isinstance(value, float) and not math.isfinite(value):
        raise ValueError(f"{ctx}: non-finite number is not valid JSON")
    return value


def _encode_number(value: Any, ctx: str) -> int | float:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise ValueError(f"{ctx}: expected number")
    if isinstance(value, float) and not math.isfinite(value):
        raise ValueError(f"{ctx}: non-finite number is not valid JSON")
    return value


def _decode_bool(value: Any, ctx: str) -> bool:
    if not isinstance(value, bool):
        raise ValueError(f"{ctx}: expected boolean")
    return value


def _encode_bool(value: Any, ctx: str) -> bool:
    if not isinstance(value, bool):
        raise ValueError(f"{ctx}: expected boolean")
    return value


def _decode_nullable(value: Any, fn: Callable[[Any, str], Any], ctx: str) -> Any:
    if value is None:
        return None
    return fn(value, ctx)


def _encode_nullable(value: Any, fn: Callable[[Any, str], Any], ctx: str) -> Any:
    if value is None:
        return None
    return fn(value, ctx)


def _decode_list(value: Any, item_fn: Callable[[Any, str], Any], ctx: str) -> list[Any]:
    if not isinstance(value, list):
        raise ValueError(f"{ctx}: expected array")
    return [item_fn(item, f"{ctx}[{idx}]") for idx, item in enumerate(value)]


def _encode_list(value: Any, item_fn: Callable[[Any, str], Any], ctx: str) -> list[Any]:
    if isinstance(value, (str, bytes)) or not isinstance(value, (list, tuple)):
        raise ValueError(f"{ctx}: expected list")
    return [item_fn(item, f"{ctx}[{idx}]") for idx, item in enumerate(value)]


def _decode_dict(value: Any, val_fn: Callable[[Any, str], Any], ctx: str) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise ValueError(f"{ctx}: expected object")
    out: dict[str, Any] = {}
    for key, val in value.items():
        if not isinstance(key, str):
            raise ValueError(f"{ctx}: object keys must be strings")
        out[key] = val_fn(val, f"{ctx}[{key!r}]")
    return out


def _encode_dict(value: Any, val_fn: Callable[[Any, str], Any], ctx: str) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise ValueError(f"{ctx}: expected dict")
    out: dict[str, Any] = {}
    for key, val in value.items():
        if not isinstance(key, str):
            raise ValueError(f"{ctx}: dictionary keys must be strings")
        out[key] = val_fn(val, f"{ctx}[{key!r}]")
    return out


def _decode_enum(enum_cls: type[Enum], value: Any, ctx: str, *, kind: str) -> Any:
    if kind == "str":
        if not isinstance(value, str):
            raise ValueError(f"{ctx}: expected string enum value")
    elif kind == "int":
        if isinstance(value, bool) or not isinstance(value, int):
            raise ValueError(f"{ctx}: expected integer enum value")
    else:
        if isinstance(value, bool) or not isinstance(value, (int, float)):
            raise ValueError(f"{ctx}: expected numeric enum value")
        if isinstance(value, float) and not math.isfinite(value):
            raise ValueError(f"{ctx}: non-finite enum value")
    try:
        return enum_cls(value)
    except ValueError as exc:
        raise ValueError(f"{ctx}: invalid {enum_cls.__name__} value {value!r}") from exc


def _encode_enum(enum_cls: type[Enum], value: Any, ctx: str, *, kind: str) -> Any:
    if isinstance(value, enum_cls):
        return value.value
    return _decode_enum(enum_cls, value, ctx, kind=kind).value


def _encode_object(obj_cls: type[Any], value: Any, ctx: str) -> dict[str, Any]:
    if not isinstance(value, obj_cls):
        raise ValueError(f"{ctx}: expected {obj_cls.__name__}")
    return value.to_dict()


`)

	// Emit all classes first (enums and dataclasses).
	emittedAliases := map[string]bool{}
	for _, meta := range ctx.modelList {
		m := meta.Model
		switch m.Kind {
		case ModelEnum:
			renderPyEnum(&b, meta)
		case ModelObject:
			renderPyObject(&b, meta, ctx)
		}
	}
	// Emit aliases and unions after all classes in topological order.
	for _, meta := range ctx.modelList {
		m := meta.Model
		switch m.Kind {
		case ModelAlias:
			renderPyAlias(&b, meta, ctx, emittedAliases)
			emittedAliases[m.Name] = true
		case ModelUnion:
			renderPyUnion(&b, meta, ctx, emittedAliases)
			emittedAliases[m.Name] = true
		}
	}
	return b.String()
}

func renderPyEnum(b *strings.Builder, meta *pyModelMeta) {
	m := meta.Model
	if d := safeFreeText(m.Description); d != "" {
		fmt.Fprintf(b, "# %s\n", pyComment(d))
	}
	base := "StrEnum"
	kind := "str"
	if m.EnumKind == TypeInt {
		allInt := true
		for _, v := range m.EnumValues {
			if _, err := strconv.ParseInt(v.Value, 10, 64); err != nil {
				allInt = false
				break
			}
		}
		if allInt {
			base = "IntEnum"
			kind = "int"
		} else {
			base = "Enum"
			kind = "number"
		}
	}
	fmt.Fprintf(b, "class %s(%s):\n", meta.ClassName, base)
	used := map[string]bool{}
	for _, v := range m.EnumValues {
		member := pyEnumMemberName(v.Name, used)
		literal := v.Value
		if m.EnumKind == TypeString {
			unquoted, err := strconv.Unquote(v.Value)
			if err != nil {
				unquoted = v.Value
			}
			literal = pyQuote(unquoted)
		}
		fmt.Fprintf(b, "    %s = %s\n", member, literal)
	}
	b.WriteString("\n\n")
	fmt.Fprintf(b, "def _decode_%s(_value: Any, _ctx: str) -> %s:\n", meta.HelperSlug, meta.ClassName)
	fmt.Fprintf(b, "    return _decode_enum(%s, _value, _ctx, kind=%s)\n\n\n", meta.ClassName, pyQuote(kind))
	fmt.Fprintf(b, "def _encode_%s(_value: Any, _ctx: str) -> Any:\n", meta.HelperSlug)
	fmt.Fprintf(b, "    return _encode_enum(%s, _value, _ctx, kind=%s)\n\n\n", meta.ClassName, pyQuote(kind))
}

func renderPyObject(b *strings.Builder, meta *pyModelMeta, ctx *pyContext) {
	m := meta.Model
	declaredConst := "_" + strings.ToUpper(meta.HelperSlug) + "_DECLARED_KEYS"
	var declaredLits []string
	for _, p := range m.Properties {
		declaredLits = append(declaredLits, pyQuote(p.JSONName))
	}
	fmt.Fprintf(b, "%s: frozenset[str] = frozenset({%s})\n\n\n", declaredConst, strings.Join(declaredLits, ", "))

	if d := safeFreeText(m.Description); d != "" {
		fmt.Fprintf(b, "# %s\n", pyComment(d))
	}
	b.WriteString("@dataclass(kw_only=True)\n")
	fmt.Fprintf(b, "class %s:\n", meta.ClassName)
	if len(m.Properties) == 0 && m.Additional == nil {
		b.WriteString("    pass\n")
	}
	for _, p := range m.Properties {
		fieldName := meta.FieldNames[p.JSONName]
		if d := safeFreeText(p.Description); d != "" {
			fmt.Fprintf(b, "    # %s\n", pyComment(d))
		}
		typExpr := pyTypeExpr(p.Type, ctx)
		if p.Required {
			fmt.Fprintf(b, "    %s: %s  # JSON %s\n", fieldName, typExpr, pyComment(pyQuote(p.JSONName)))
		} else {
			fmt.Fprintf(b, "    %s: %s | _UnsetType = UNSET  # JSON %s\n", fieldName, typExpr, pyComment(pyQuote(p.JSONName)))
		}
	}
	if m.Additional != nil {
		fmt.Fprintf(b, "    additional_properties: dict[str, %s] = field(default_factory=dict)\n", pyTypeExpr(m.Additional, ctx))
	}

	// to_dict
	b.WriteString("\n    def to_dict(self) -> dict[str, Any]:\n")
	b.WriteString("        _out: dict[str, Any] = {}\n")
	for _, p := range m.Properties {
		fieldName := meta.FieldNames[p.JSONName]
		keyLit := pyQuote(p.JSONName)
		ctxLit := pyQuote(m.Name + "." + p.JSONName)
		enc := pyEncodeFn(p.Type, ctx)
		if p.Required {
			fmt.Fprintf(b, "        _val = self.%s\n", fieldName)
			fmt.Fprintf(b, "        if isinstance(_val, _UnsetType):\n")
			fmt.Fprintf(b, "            raise ValueError(%s)\n", pyQuote(m.Name+": missing required property "+p.JSONName))
			fmt.Fprintf(b, "        _out[%s] = (%s)(_val, %s)\n", keyLit, enc, ctxLit)
		} else {
			fmt.Fprintf(b, "        _val = self.%s\n", fieldName)
			fmt.Fprintf(b, "        if not isinstance(_val, _UnsetType):\n")
			fmt.Fprintf(b, "            _out[%s] = (%s)(_val, %s)\n", keyLit, enc, ctxLit)
		}
	}
	if m.Additional != nil {
		addEnc := pyEncodeFn(m.Additional, ctx)
		b.WriteString("        for _key, _val in self.additional_properties.items():\n")
		b.WriteString("            if not isinstance(_key, str):\n")
		fmt.Fprintf(b, "                raise ValueError(%s)\n", pyQuote(m.Name+": additional property key must be a string"))
		fmt.Fprintf(b, "            if _key in %s:\n", declaredConst)
		fmt.Fprintf(b, "                raise ValueError(%s + repr(_key) + %s)\n", pyQuote(m.Name+": additional property "), pyQuote(" collides with declared field"))
		fmt.Fprintf(b, "            _out[_key] = (%s)(_val, %s + repr(_key) + \"]\")\n", addEnc, pyQuote(m.Name+"["))
	}
	b.WriteString("        return _out\n")

	// from_dict
	b.WriteString("\n    @classmethod\n")
	fmt.Fprintf(b, "    def from_dict(cls, _raw: Any) -> %s:\n", meta.ClassName)
	b.WriteString("        if not isinstance(_raw, dict):\n")
	fmt.Fprintf(b, "            raise ValueError(%s)\n", pyQuote(m.Name+": expected JSON object"))
	b.WriteString("        _kwargs: dict[str, Any] = {}\n")
	for _, p := range m.Properties {
		fieldName := meta.FieldNames[p.JSONName]
		keyLit := pyQuote(p.JSONName)
		ctxLit := pyQuote(m.Name + "." + p.JSONName)
		dec := pyDecodeFn(p.Type, ctx)
		fmt.Fprintf(b, "        if %s in _raw:\n", keyLit)
		fmt.Fprintf(b, "            _kwargs[%s] = (%s)(_raw[%s], %s)\n", pyQuote(fieldName), dec, keyLit, ctxLit)
		if p.Required {
			b.WriteString("        else:\n")
			fmt.Fprintf(b, "            raise ValueError(%s)\n", pyQuote(m.Name+": missing required property "+p.JSONName))
		}
	}
	if m.Additional == nil {
		b.WriteString("        for _key in _raw:\n")
		fmt.Fprintf(b, "            if _key not in %s:\n", declaredConst)
		fmt.Fprintf(b, "                raise ValueError(%s + repr(_key))\n", pyQuote(m.Name+": unexpected property "))
	} else {
		addDec := pyDecodeFn(m.Additional, ctx)
		b.WriteString("        _extra: dict[str, Any] = {}\n")
		b.WriteString("        for _key, _val in _raw.items():\n")
		fmt.Fprintf(b, "            if not isinstance(_key, str):\n")
		fmt.Fprintf(b, "                raise ValueError(%s)\n", pyQuote(m.Name+": object keys must be strings"))
		fmt.Fprintf(b, "            if _key not in %s:\n", declaredConst)
		fmt.Fprintf(b, "                _extra[_key] = (%s)(_val, %s + repr(_key) + \"]\")\n", addDec, pyQuote(m.Name+"["))
		b.WriteString("        _kwargs[\"additional_properties\"] = _extra\n")
	}
	b.WriteString("        return cls(**_kwargs)\n")

	if m.Request {
		b.WriteString("\n    def validate(self) -> None:\n")
		b.WriteString("        self.to_dict()\n")
	}
	b.WriteString("\n\n")
}

func renderPyAlias(b *strings.Builder, meta *pyModelMeta, ctx *pyContext, emitted map[string]bool) {
	m := meta.Model
	if d := safeFreeText(m.Description); d != "" {
		fmt.Fprintf(b, "# %s\n", pyComment(d))
	}
	rhs := pyAliasTypeExpr(m.Alias, ctx, emitted)
	fmt.Fprintf(b, "%s: TypeAlias = %s\n\n\n", meta.ClassName, rhs)
	fmt.Fprintf(b, "def _decode_%s(_value: Any, _ctx: str) -> Any:\n", meta.HelperSlug)
	fmt.Fprintf(b, "    return (%s)(_value, _ctx)\n\n\n", pyDecodeFn(m.Alias, ctx))
	fmt.Fprintf(b, "def _encode_%s(_value: Any, _ctx: str) -> Any:\n", meta.HelperSlug)
	fmt.Fprintf(b, "    return (%s)(_value, _ctx)\n\n\n", pyEncodeFn(m.Alias, ctx))
}

func renderPyUnion(b *strings.Builder, meta *pyModelMeta, ctx *pyContext, emitted map[string]bool) {
	m := meta.Model
	if d := safeFreeText(m.Description); d != "" {
		fmt.Fprintf(b, "# %s\n", pyComment(d))
	}
	var parts []string
	var classNames []string
	seenClass := map[string]bool{}
	for _, v := range m.Variants {
		vm := ctx.models[v.Model]
		part := vm.ClassName
		if (vm.Model.Kind == ModelAlias || vm.Model.Kind == ModelUnion) && !emitted[v.Model] {
			part = pyQuote(part)
		}
		parts = append(parts, part)
		if !seenClass[vm.ClassName] {
			seenClass[vm.ClassName] = true
			classNames = append(classNames, vm.ClassName)
		}
	}
	// Use typing.Union so forward string references remain valid at runtime if
	// a cyclic union ever occurs.
	if len(parts) == 1 {
		fmt.Fprintf(b, "%s: TypeAlias = %s\n\n\n", meta.ClassName, parts[0])
	} else {
		fmt.Fprintf(b, "%s: TypeAlias = Union[%s]\n\n\n", meta.ClassName, strings.Join(parts, ", "))
	}

	discLit := pyQuote(m.Discriminator)
	fmt.Fprintf(b, "def _decode_%s(_value: Any, _ctx: str) -> %s:\n", meta.HelperSlug, meta.ClassName)
	b.WriteString("    if not isinstance(_value, dict):\n")
	fmt.Fprintf(b, "        raise ValueError(f\"{_ctx}: expected JSON object\")\n")
	fmt.Fprintf(b, "    if %s not in _value:\n", discLit)
	fmt.Fprintf(b, "        raise ValueError(_ctx + %s)\n", pyQuote(": missing discriminator "+m.Discriminator))
	fmt.Fprintf(b, "    _tag = _value[%s]\n", discLit)
	b.WriteString("    if not isinstance(_tag, str):\n")
	fmt.Fprintf(b, "        raise ValueError(_ctx + %s)\n", pyQuote(": discriminator "+m.Discriminator+" must be a string"))
	for i, v := range m.Variants {
		kw := "if"
		if i > 0 {
			kw = "elif"
		}
		vm := ctx.models[v.Model]
		fmt.Fprintf(b, "    %s _tag == %s:\n", kw, pyQuote(v.Value))
		fmt.Fprintf(b, "        return %s.from_dict(_value)\n", vm.ClassName)
	}
	b.WriteString("    raise ValueError(_ctx + \": unknown discriminator \" + repr(_tag))\n\n\n")

	// Encode: map each variant class to the set of discriminator values it is
	// allowed to carry so mismatched tags are never emitted silently.
	allowedByClass := map[string][]string{}
	for _, v := range m.Variants {
		vm := ctx.models[v.Model]
		allowedByClass[vm.ClassName] = append(allowedByClass[vm.ClassName], pyQuote(v.Value))
	}
	fmt.Fprintf(b, "def _encode_%s(_value: Any, _ctx: str) -> dict[str, Any]:\n", meta.HelperSlug)
	for _, clsName := range classNames {
		fmt.Fprintf(b, "    if isinstance(_value, %s):\n", clsName)
		b.WriteString("        _data = _value.to_dict()\n")
		fmt.Fprintf(b, "        if _data.get(%s) not in (%s,):\n", discLit, strings.Join(allowedByClass[clsName], ", "))
		fmt.Fprintf(b, "            raise ValueError(_ctx + %s)\n", pyQuote(": discriminator "+m.Discriminator+" does not match variant "+clsName))
		b.WriteString("        return _data\n")
	}
	fmt.Fprintf(b, "    raise ValueError(_ctx + %s)\n\n\n", pyQuote(": expected one of "+strings.Join(classNames, ", ")))
}

func pyTypeExpr(t *Type, ctx *pyContext) string {
	if t == nil {
		return "Any"
	}
	var base string
	switch t.Kind {
	case TypeAny:
		return "Any"
	case TypeString:
		base = "str"
	case TypeInt:
		base = "int"
	case TypeNumber:
		base = "int | float"
	case TypeBool:
		base = "bool"
	case TypeArray:
		base = "list[" + pyTypeExpr(t.Items, ctx) + "]"
	case TypeMap:
		base = "dict[str, " + pyTypeExpr(t.MapValue, ctx) + "]"
	case TypeModel:
		base = ctx.models[t.Ref].ClassName
	default:
		return "Any"
	}
	if t.Nullable {
		return base + " | None"
	}
	return base
}

// pyAliasTypeExpr emits a runtime-safe TypeAlias RHS; references to aliases
// not yet emitted use string forward references inside Union/list/dict.
func pyAliasTypeExpr(t *Type, ctx *pyContext, emitted map[string]bool) string {
	if t == nil {
		return "Any"
	}
	var base string
	switch t.Kind {
	case TypeAny:
		return "Any"
	case TypeString:
		base = "str"
	case TypeInt:
		base = "int"
	case TypeNumber:
		base = "Union[int, float]"
	case TypeBool:
		base = "bool"
	case TypeArray:
		base = "list[" + pyAliasTypeExpr(t.Items, ctx, emitted) + "]"
	case TypeMap:
		base = "dict[str, " + pyAliasTypeExpr(t.MapValue, ctx, emitted) + "]"
	case TypeModel:
		meta := ctx.models[t.Ref]
		base = meta.ClassName
		if (meta.Model.Kind == ModelAlias || meta.Model.Kind == ModelUnion) && !emitted[t.Ref] {
			base = pyQuote(base)
		}
	default:
		return "Any"
	}
	if t.Nullable {
		return "Union[" + base + ", None]"
	}
	return base
}

func pyDecodeFn(t *Type, ctx *pyContext) string {
	if t == nil || t.Kind == TypeAny {
		return "_decode_any"
	}
	var fn string
	switch t.Kind {
	case TypeString:
		fn = "_decode_str"
	case TypeInt:
		fn = "_decode_int"
	case TypeNumber:
		fn = "_decode_number"
	case TypeBool:
		fn = "_decode_bool"
	case TypeArray:
		fn = "lambda _v, _c: _decode_list(_v, " + pyDecodeFn(t.Items, ctx) + ", _c)"
	case TypeMap:
		fn = "lambda _v, _c: _decode_dict(_v, " + pyDecodeFn(t.MapValue, ctx) + ", _c)"
	case TypeModel:
		meta := ctx.models[t.Ref]
		if meta.Model.Kind == ModelObject {
			fn = "lambda _v, _c: " + meta.ClassName + ".from_dict(_v)"
		} else {
			fn = "_decode_" + meta.HelperSlug
		}
	default:
		return "_decode_any"
	}
	if t.Nullable {
		return "lambda _v, _c: _decode_nullable(_v, " + fn + ", _c)"
	}
	return fn
}

func pyEncodeFn(t *Type, ctx *pyContext) string {
	if t == nil || t.Kind == TypeAny {
		return "_encode_any"
	}
	var fn string
	switch t.Kind {
	case TypeString:
		fn = "_encode_str"
	case TypeInt:
		fn = "_encode_int"
	case TypeNumber:
		fn = "_encode_number"
	case TypeBool:
		fn = "_encode_bool"
	case TypeArray:
		fn = "lambda _v, _c: _encode_list(_v, " + pyEncodeFn(t.Items, ctx) + ", _c)"
	case TypeMap:
		fn = "lambda _v, _c: _encode_dict(_v, " + pyEncodeFn(t.MapValue, ctx) + ", _c)"
	case TypeModel:
		meta := ctx.models[t.Ref]
		if meta.Model.Kind == ModelObject {
			fn = "lambda _v, _c: _encode_object(" + meta.ClassName + ", _v, _c)"
		} else {
			fn = "_encode_" + meta.HelperSlug
		}
	default:
		return "_encode_any"
	}
	if t.Nullable {
		return "lambda _v, _c: _encode_nullable(_v, " + fn + ", _c)"
	}
	return fn
}

func renderPyOperations(ctx *pyContext, doc *specDoc, specDigest string) string {
	var b strings.Builder
	b.WriteString(pyHeader(doc.OpenAPI, specDigest))
	b.WriteString("\nfrom __future__ import annotations\n\n")
	b.WriteString("from dataclasses import dataclass\n")
	needsJSON := false
	needsRawJSON := false
	needsUnset := false
	modelImports := map[string]bool{}
	for _, om := range ctx.ops {
		op := om.Op
		if op.body != nil {
			needsRawJSON = true
			if op.BodyType != "" {
				needsJSON = true
				needsUnset = true
				meta := ctx.models[op.BodyType]
				modelImports[meta.ClassName] = true
				if meta.Model.Kind != ModelObject {
					modelImports["_encode_"+meta.HelperSlug] = true
				} else {
					modelImports["_encode_object"] = true
				}
			}
		}
		for _, r := range op.responseTypes {
			if r.Type != nil && r.Type.Kind == TypeModel {
				meta := ctx.models[r.Type.Ref]
				modelImports[meta.ClassName] = true
				if meta.Model.Kind != ModelObject {
					modelImports["_decode_"+meta.HelperSlug] = true
				}
			}
		}
	}
	if needsJSON {
		b.WriteString("import json\n")
	}
	b.WriteString("from typing import Any\n\n")
	clientImports := []string{"Client", "RawResponse", "_format_scalar", "encode_path_value", "render_path"}
	if needsRawJSON {
		clientImports = append(clientImports, "_validate_raw_json_body")
	}
	sort.Strings(clientImports)
	fmt.Fprintf(&b, "from .client import %s\n", strings.Join(clientImports, ", "))
	b.WriteString("from .errors import APIError, SDKError\n")
	if needsUnset {
		modelImports["UNSET"] = true
		modelImports["_UnsetType"] = true
	}
	if len(modelImports) > 0 {
		names := sortedMapKeys(modelImports)
		fmt.Fprintf(&b, "from .models import %s\n", strings.Join(names, ", "))
	}
	b.WriteString("\n\n")

	for _, om := range ctx.ops {
		renderPyOperation(&b, om, ctx)
	}
	return b.String()
}

func renderPyOperation(b *strings.Builder, om pyOpMeta, ctx *pyContext) {
	op := om.Op
	var dataTypes []string
	seenType := map[string]bool{}
	hasDefaultResp := false
	for _, r := range op.responseTypes {
		if r.Type == nil || r.Type.Kind != TypeModel {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(r.Status), "default") {
			hasDefaultResp = true
		}
		cls := ctx.models[r.Type.Ref].ClassName
		if !seenType[cls] {
			seenType[cls] = true
			dataTypes = append(dataTypes, cls)
		}
	}
	dataAnnot := "Any"
	if len(dataTypes) > 0 {
		dataAnnot = strings.Join(dataTypes, " | ")
		if !hasDefaultResp {
			dataAnnot += " | None"
		}
	}

	b.WriteString("@dataclass(frozen=True, kw_only=True)\n")
	fmt.Fprintf(b, "class %s:\n", om.ResultClass)
	b.WriteString("    status: int\n")
	b.WriteString("    headers: tuple[tuple[str, str], ...]\n")
	b.WriteString("    body: bytes\n")
	fmt.Fprintf(b, "    data: %s = None\n\n\n", dataAnnot)

	if s := safeFreeText(op.Summary); s != "" {
		fmt.Fprintf(b, "# %s\n", pyComment(s))
	}
	fmt.Fprintf(b, "def %s(\n    client: Client,\n", om.FuncName)
	b.WriteString("    *,\n")
	// Emit required parameters before optional parameters for readability.
	for i, p := range op.paramsList {
		if !p.Required {
			continue
		}
		fmt.Fprintf(b, "    %s: %s,\n", om.ParamNames[i], pyParamType(p))
	}
	for i, p := range op.paramsList {
		if p.Required {
			continue
		}
		fmt.Fprintf(b, "    %s: %s | None = None,\n", om.ParamNames[i], pyParamType(p))
	}
	if op.body != nil && op.BodyType != "" {
		meta := ctx.models[op.BodyType]
		fmt.Fprintf(b, "    body: %s | _UnsetType = UNSET,\n", meta.ClassName)
	}
	if op.body != nil {
		b.WriteString("    raw_body: str | bytes | None = None,\n")
	}
	fmt.Fprintf(b, "    timeout: float | None = None,\n) -> %s:\n", om.ResultClass)

	// Required checks (guarding against runtime None).
	for i, p := range op.paramsList {
		if !p.Required {
			continue
		}
		fmt.Fprintf(b, "    if %s is None:\n", om.ParamNames[i])
		fmt.Fprintf(b, "        raise SDKError(%s)\n", pyQuote(p.Name+" is required"))
	}

	// Body serialization / validation.
	b.WriteString("    _body: bytes | None = None\n")
	if op.body != nil {
		if op.BodyType != "" {
			meta := ctx.models[op.BodyType]
			var encCall string
			if meta.Model.Kind == ModelObject {
				encCall = fmt.Sprintf("_encode_object(%s, body, %s)", meta.ClassName, pyQuote(op.GoName+".body"))
			} else {
				encCall = fmt.Sprintf("_encode_%s(body, %s)", meta.HelperSlug, pyQuote(op.GoName+".body"))
			}
			b.WriteString("    if not isinstance(body, _UnsetType):\n")
			fmt.Fprintf(b, "        _body = json.dumps(%s, allow_nan=False, ensure_ascii=False, separators=(\",\", \":\")).encode(\"utf-8\")\n", encCall)
			b.WriteString("    elif raw_body is not None:\n")
			b.WriteString("        _body = _validate_raw_json_body(raw_body)\n")
			if op.body.Required {
				b.WriteString("    else:\n")
				b.WriteString("        raise SDKError(\"body is required\")\n")
			}
		} else {
			b.WriteString("    if raw_body is not None:\n")
			b.WriteString("        _body = _validate_raw_json_body(raw_body)\n")
			if op.body.Required {
				b.WriteString("    else:\n")
				b.WriteString("        raise SDKError(\"body is required\")\n")
			}
		}
	}

	// Path substitution.
	hasPath := false
	for _, p := range op.paramsList {
		if p.In == "path" {
			hasPath = true
			break
		}
	}
	if hasPath {
		b.WriteString("    _path_values: dict[str, str] = {}\n")
		for i, p := range op.paramsList {
			if p.In != "path" {
				continue
			}
			pn := om.ParamNames[i]
			kind := pyScalarKind(p.Kind)
			if p.Array {
				fmt.Fprintf(b, "    if isinstance(%s, (str, bytes)) or not isinstance(%s, (list, tuple)):\n", pn, pn)
				fmt.Fprintf(b, "        raise SDKError(%s)\n", pyQuote("parameter "+p.Name+" must be a list"))
				fmt.Fprintf(b, "    _path_values[%s] = \",\".join(encode_path_value(_format_scalar(%s, _item, %s)) for _item in %s)\n",
					pyQuote(p.Name), pyQuote(kind), pyQuote(p.Name), pn)
			} else {
				fmt.Fprintf(b, "    _path_values[%s] = encode_path_value(_format_scalar(%s, %s, %s))\n",
					pyQuote(p.Name), pyQuote(kind), pn, pyQuote(p.Name))
			}
		}
		fmt.Fprintf(b, "    _path = render_path(%s, _path_values)\n", pyQuote(op.Path))
	} else {
		fmt.Fprintf(b, "    _path = %s\n", pyQuote(op.Path))
	}

	// Query entries.
	b.WriteString("    _query: list[tuple[str, str]] = []\n")
	for i, p := range op.paramsList {
		if p.In != "query" {
			continue
		}
		pn := om.ParamNames[i]
		kind := pyScalarKind(p.Kind)
		fmt.Fprintf(b, "    if %s is not None:\n", pn)
		if p.Array {
			fmt.Fprintf(b, "        if isinstance(%s, (str, bytes)) or not isinstance(%s, (list, tuple)):\n", pn, pn)
			fmt.Fprintf(b, "            raise SDKError(%s)\n", pyQuote("parameter "+p.Name+" must be a list"))
			if p.Explode && (p.Style == "" || p.Style == "form") {
				fmt.Fprintf(b, "        for _item in %s:\n", pn)
				fmt.Fprintf(b, "            _query.append((%s, _format_scalar(%s, _item, %s)))\n",
					pyQuote(p.Name), pyQuote(kind), pyQuote(p.Name))
			} else {
				sep := ","
				switch p.Style {
				case "spacedelimited":
					sep = " "
				case "pipedelimited":
					sep = "|"
				}
				fmt.Fprintf(b, "        _query.append((%s, %s.join(_format_scalar(%s, _item, %s) for _item in %s)))\n",
					pyQuote(p.Name), pyQuote(sep), pyQuote(kind), pyQuote(p.Name), pn)
			}
		} else {
			fmt.Fprintf(b, "        _query.append((%s, _format_scalar(%s, %s, %s)))\n",
				pyQuote(p.Name), pyQuote(kind), pn, pyQuote(p.Name))
		}
	}

	// Header entries.
	b.WriteString("    _headers: list[tuple[str, str]] = []\n")
	for i, p := range op.paramsList {
		if p.In != "header" {
			continue
		}
		pn := om.ParamNames[i]
		kind := pyScalarKind(p.Kind)
		fmt.Fprintf(b, "    if %s is not None:\n", pn)
		if p.Array {
			fmt.Fprintf(b, "        if isinstance(%s, (str, bytes)) or not isinstance(%s, (list, tuple)):\n", pn, pn)
			fmt.Fprintf(b, "            raise SDKError(%s)\n", pyQuote("parameter "+p.Name+" must be a list"))
			fmt.Fprintf(b, "        _headers.append((%s, \",\".join(_format_scalar(%s, _item, %s) for _item in %s)))\n",
				pyQuote(p.Name), pyQuote(kind), pyQuote(p.Name), pn)
		} else {
			fmt.Fprintf(b, "        _headers.append((%s, _format_scalar(%s, %s, %s)))\n",
				pyQuote(p.Name), pyQuote(kind), pn, pyQuote(p.Name))
		}
	}

	b.WriteString("    _raw = client.request(\n")
	fmt.Fprintf(b, "        method=%s,\n", pyQuote(op.Method))
	b.WriteString("        path=_path,\n")
	b.WriteString("        query=_query,\n")
	b.WriteString("        headers=_headers,\n")
	b.WriteString("        body=_body,\n")
	b.WriteString("        timeout=timeout,\n")
	b.WriteString("    )\n")

	if len(dataTypes) > 0 {
		b.WriteString("    if 200 <= _raw.status < 300:\n")
		fmt.Fprintf(b, "        _data = _decode_%s(client, _raw)\n", om.FuncName)
		fmt.Fprintf(b, "        return %s(status=_raw.status, headers=_raw.headers, body=_raw.body, data=_data)\n", om.ResultClass)
		b.WriteString("    _decode_error: str | None = None\n")
		b.WriteString("    _data = None\n")
		b.WriteString("    try:\n")
		fmt.Fprintf(b, "        _data = _decode_%s(client, _raw)\n", om.FuncName)
		b.WriteString("    except (SDKError, ValueError) as _exc:\n")
		b.WriteString("        _decode_error = str(_exc)\n")
		b.WriteString("    raise APIError(status=_raw.status, headers=_raw.headers, body=_raw.body, data=_data, decode_error=_decode_error)\n\n\n")
		renderPyDecodeHelper(b, om, ctx)
	} else {
		b.WriteString("    if 200 <= _raw.status < 300:\n")
		fmt.Fprintf(b, "        return %s(status=_raw.status, headers=_raw.headers, body=_raw.body, data=None)\n", om.ResultClass)
		b.WriteString("    raise APIError(status=_raw.status, headers=_raw.headers, body=_raw.body, data=None)\n\n\n")
	}
}

func renderPyDecodeHelper(b *strings.Builder, om pyOpMeta, ctx *pyContext) {
	op := om.Op
	fmt.Fprintf(b, "def _decode_%s(_client: Client, _raw: RawResponse) -> Any:\n", om.FuncName)
	var exact []responseType
	var ranges []responseType
	var defaultResp *responseType
	for _, r := range op.responseTypes {
		if r.Type == nil || r.Type.Kind != TypeModel {
			continue
		}
		s := strings.ToLower(strings.TrimSpace(r.Status))
		if s == "default" {
			cp := r
			defaultResp = &cp
			continue
		}
		if _, err := strconv.Atoi(s); err == nil {
			exact = append(exact, r)
			continue
		}
		if len(s) == 3 && s[0] >= '1' && s[0] <= '5' && (s[1] == 'x' || s[2] == 'x') {
			ranges = append(ranges, r)
		}
	}
	branchIdx := 0
	emitDecode := func(r responseType) {
		meta := ctx.models[r.Type.Ref]
		if meta.Model.Kind == ModelObject {
			fmt.Fprintf(b, "        return %s.from_dict(_client.decode_json(_raw))\n", meta.ClassName)
		} else {
			fmt.Fprintf(b, "        return _decode_%s(_client.decode_json(_raw), %s)\n", meta.HelperSlug, pyQuote(op.GoName+"."+r.Status))
		}
	}
	for _, r := range exact {
		n, _ := strconv.Atoi(strings.TrimSpace(r.Status))
		kw := "if"
		if branchIdx > 0 {
			kw = "elif"
		}
		branchIdx++
		fmt.Fprintf(b, "    %s _raw.status == %d:\n", kw, n)
		emitDecode(r)
	}
	for _, r := range ranges {
		s := strings.ToLower(strings.TrimSpace(r.Status))
		kw := "if"
		if branchIdx > 0 {
			kw = "elif"
		}
		branchIdx++
		fmt.Fprintf(b, "    %s _raw.status // 100 == %c:\n", kw, s[0])
		emitDecode(r)
	}
	if defaultResp != nil {
		if branchIdx > 0 {
			b.WriteString("    else:\n")
			emitDecode(*defaultResp)
		} else {
			meta := ctx.models[defaultResp.Type.Ref]
			if meta.Model.Kind == ModelObject {
				fmt.Fprintf(b, "    return %s.from_dict(_client.decode_json(_raw))\n", meta.ClassName)
			} else {
				fmt.Fprintf(b, "    return _decode_%s(_client.decode_json(_raw), %s)\n", meta.HelperSlug, pyQuote(op.GoName+"."+defaultResp.Status))
			}
		}
	} else {
		b.WriteString("    return None\n")
	}
	b.WriteString("\n\n")
}

func renderPyInit(ctx *pyContext, doc *specDoc, specDigest string) string {
	var b strings.Builder
	b.WriteString(pyHeader(doc.OpenAPI, specDigest))
	b.WriteString("\nfrom __future__ import annotations\n\n")
	b.WriteString(`from .client import (
    AuthHook,
    Client,
    DEFAULT_MAX_RESPONSE_BYTES,
    DEFAULT_TIMEOUT_SECONDS,
    RawResponse,
    Request,
    encode_path_value,
    env_bearer_auth,
    env_header_auth,
    render_path,
)
from .errors import (
    APIError,
    RequestTimeoutError,
    ResponseTooLargeError,
    SDKError,
)
from .models import UNSET
`)
	exports := []string{
		"APIError", "AuthHook", "Client", "DEFAULT_MAX_RESPONSE_BYTES",
		"DEFAULT_TIMEOUT_SECONDS", "RawResponse", "Request",
		"RequestTimeoutError", "ResponseTooLargeError", "SDKError", "UNSET",
		"encode_path_value", "env_bearer_auth", "env_header_auth", "render_path",
	}
	if len(ctx.modelList) > 0 {
		var modelNames []string
		for _, m := range ctx.modelList {
			modelNames = append(modelNames, m.ClassName)
			exports = append(exports, m.ClassName)
		}
		sort.Strings(modelNames)
		fmt.Fprintf(&b, "from .models import %s\n", strings.Join(modelNames, ", "))
	}
	if len(ctx.ops) > 0 {
		var opNames []string
		for _, om := range ctx.ops {
			opNames = append(opNames, om.FuncName, om.ResultClass)
			exports = append(exports, om.FuncName, om.ResultClass)
		}
		sort.Strings(opNames)
		fmt.Fprintf(&b, "from .operations import %s\n", strings.Join(opNames, ", "))
	}
	sort.Strings(exports)
	b.WriteString("\n__all__ = [\n")
	for _, name := range exports {
		fmt.Fprintf(&b, "    %s,\n", pyQuote(name))
	}
	b.WriteString("]\n")
	return b.String()
}

func renderPyProject(ctx *pyContext) string {
	return fmt.Sprintf(`[project]
name = %s
version = "0.0.0"
description = "Generated by GoRequest sdkgen; Python 3.11+ standard library only."
requires-python = ">=3.11"
dependencies = []
`, pyQuote(ctx.distName))
}

func renderPyVerify(ctx *pyContext) string {
	var b strings.Builder
	b.WriteString("# Generated manual verification entry. It sends nothing unless\n")
	b.WriteString("# GOREQUEST_VERIFY_BASE_URL points at a loopback or test server.\n")
	b.WriteString("from __future__ import annotations\n\n")
	b.WriteString("import os\nimport sys\n\n")
	fmt.Fprintf(&b, "from %s import Client, env_bearer_auth\n", ctx.pkg)
	var target *pyOpMeta
	for i := range ctx.ops {
		op := ctx.ops[i].Op
		if op.Method == "GET" && len(op.paramsList) == 0 && op.body == nil {
			target = &ctx.ops[i]
			break
		}
	}
	if target != nil {
		fmt.Fprintf(&b, "from %s.operations import %s\n", ctx.pkg, target.FuncName)
	}
	b.WriteString(`

def main() -> int:
    base = os.environ.get("GOREQUEST_VERIFY_BASE_URL", "").strip()
    if not base:
        print("Set GOREQUEST_VERIFY_BASE_URL to a loopback/test base URL; no request was sent.", file=sys.stderr)
        return 2
    auth = env_bearer_auth("GOREQUEST_API_TOKEN") if os.environ.get("GOREQUEST_API_TOKEN") else None
    client = Client(base_url=base, auth=auth)
`)
	if target != nil {
		fmt.Fprintf(&b, "    result = %s(client)\n", target.FuncName)
		b.WriteString("    print(f\"status={result.status} bytes={len(result.body)}\")\n")
	} else {
		b.WriteString("    _ = client\n")
		b.WriteString("    print(\"SDK constructed. No parameterless GET operation exists to verify automatically.\")\n")
	}
	b.WriteString("    return 0\n\n\nif __name__ == \"__main__\":\n    raise SystemExit(main())\n")
	return b.String()
}

func renderPyReadme(ctx *pyContext, opts Options, doc *specDoc, unsupported []UnsupportedOperation, diags []Diagnostic) string {
	var b strings.Builder
	title := safeTitle(doc.Info.Title, opts.PackageName)
	fmt.Fprintf(&b, "# %s Python SDK\n\n", mdCell(title))
	fmt.Fprintf(&b, "Generated by GoRequest sdkgen (`%s`, template `%s`) from an OpenAPI `%s` contract.\n\n", GeneratorVersion, TemplateVersionPython, doc.OpenAPI)
	fmt.Fprintf(&b, "- Package: `%s`\n- Operations: %d\n- Models: %d\n\n", opts.PackageName, len(ctx.ops), len(ctx.modelList))

	b.WriteString("## Runtime contract\n\n")
	b.WriteString("- Python 3.11+ using only the standard library (`http.client`, `ssl`, `urllib.parse`, `dataclasses`, `enum`, `json`). Zero third-party dependencies.\n")
	b.WriteString("- GoRequest never installs Python, downloads packages, or executes generated files.\n")
	b.WriteString("- `pyproject.toml` declares metadata and `requires-python = \">=3.11\"` with `dependencies = []`.\n\n")

	b.WriteString("## Usage\n\n")
	b.WriteString("```python\n")
	fmt.Fprintf(&b, "from %s import APIError, Client, env_bearer_auth\n", ctx.pkg)
	if len(ctx.ops) > 0 {
		fmt.Fprintf(&b, "from %s.operations import %s\n", ctx.pkg, ctx.ops[0].FuncName)
	}
	b.WriteString("\nclient = Client(\n    base_url=\"https://api.example.com\",\n    auth=env_bearer_auth(\"API_TOKEN\"),\n)\n")
	if len(ctx.ops) > 0 {
		fmt.Fprintf(&b, "try:\n    result = %s(client)  # fill required keyword arguments\n    print(result.status, result.data)\nexcept APIError as err:\n    print(err.status, err.data, err.decode_error)\n", ctx.ops[0].FuncName)
	}
	b.WriteString("```\n\n")

	b.WriteString("## Semantics\n\n")
	b.WriteString("- `UNSET` distinguishes an omitted JSON member from explicit `None` (JSON `null`) and from a present value. Objects preserve unknown members in `additional_properties` unless `additionalProperties: false`, in which case unknown keys raise `ValueError`.\n")
	b.WriteString("- Path parameters use `encode_path_value`, which mirrors Go's `net/url.PathEscape` safe set (`-_.~$&+:=@`, not `/`). Query arrays use `form` explode (repeated `key=value` pairs) by default; non-explode `form`, `spaceDelimited`, and `pipeDelimited` join values first. Duplicate header parameter names are rejected at generation time.\n")
	b.WriteString("- Requests use `http.client` with default TLS verification (`ssl.create_default_context()`), explicit per-call deadline timeout (`RequestTimeoutError`), bounded response reading (`ResponseTooLargeError`, default 8 MiB), **zero retries**, and **no automatic redirects** so credentials are never forwarded cross-origin.\n")
	b.WriteString("- Non-2xx responses raise `APIError` with the real status, headers tuple, bounded body, decoded `data` (when declared and valid JSON), and `decode_error` (if decoding a non-2xx body failed).\n")
	b.WriteString("- Credentials are injected at request time through `auth` (such as `env_bearer_auth` / `env_header_auth`); generated files embed no tokens, cookies, or local paths, and reject URL userinfo.\n")
	b.WriteString("- Non-ASCII names are mapped to deterministic ASCII Python identifiers while preserving exact original UTF-8 JSON keys and path template placeholders via explicit quoting. Free-form spec descriptions are emitted only as sanitized single-line `#` comments.\n\n")

	if len(ctx.ops) > 0 {
		b.WriteString("## Operations\n\n| Method | Path | Function |\n| --- | --- | --- |\n")
		for _, om := range ctx.ops {
			fmt.Fprintf(&b, "| %s | `%s` | `%s` |\n", om.Op.Method, mdCell(om.Op.Path), om.FuncName)
		}
		b.WriteString("\n")
	}
	if len(ctx.modelList) > 0 {
		b.WriteString("## Models\n\n| Type | Kind | Contract |\n| --- | --- | --- |\n")
		for _, meta := range ctx.modelList {
			fmt.Fprintf(&b, "| `%s` | %s | `%s` |\n", meta.ClassName, meta.Model.Kind, mdCell(meta.Model.Origin))
		}
		b.WriteString("\n")
	}
	if len(unsupported) > 0 {
		b.WriteString("## Not generated\n\n")
		for _, u := range unsupported {
			fmt.Fprintf(&b, "- `%s %s`: %s\n", u.Method, mdCell(u.Path), mdCell(u.Reason))
		}
		b.WriteString("\n")
	}
	if len(diags) > 0 {
		b.WriteString("## Diagnostics\n\n")
		for _, d := range diags {
			fmt.Fprintf(&b, "- [%s/%s] %s: %s\n", d.Severity, d.Code, mdCell(d.Location), mdCell(d.Message))
		}
		b.WriteString("\n")
	}
	b.WriteString("## Verification\n\n")
	b.WriteString("`verify.py` sends nothing unless you point it at a loopback/test server:\n\n")
	b.WriteString("```sh\nGOREQUEST_VERIFY_BASE_URL=http://127.0.0.1:8080 python3 verify.py\n```\n\n")
	b.WriteString("Generated files are owned through `.gorequest-sdk-manifest.json`. Manual files are never overwritten or deleted; re-running with a different language into the same directory is refused.\n")
	return b.String()
}

func assignPyFieldNames(props []Property) map[string]string {
	out := make(map[string]string, len(props))
	used := map[string]bool{}
	for _, p := range props {
		base := pySnake(p.JSONName, "field")
		if pyReservedFieldNames[base] || pyKeywords[base] {
			base += "_"
		}
		name := base
		for n := 2; used[name]; n++ {
			name = base + "_" + strconv.Itoa(n)
		}
		used[name] = true
		out[p.JSONName] = name
	}
	return out
}

func assignPyParamNames(params []paramSpec) []string {
	out := make([]string, len(params))
	used := map[string]bool{}
	for i, p := range params {
		base := pySnake(p.Name, "param")
		if pyReservedParamNames[base] || pyKeywords[base] {
			base += "_"
		}
		name := base
		for n := 2; used[name]; n++ {
			name = base + "_" + strconv.Itoa(n)
		}
		used[name] = true
		out[i] = name
	}
	return out
}

func pyParamType(p paramSpec) string {
	base := "str"
	switch p.Kind {
	case kindInt64:
		base = "int"
	case kindFloat64:
		base = "int | float"
	case kindBool:
		base = "bool"
	}
	if p.Array {
		return "list[" + base + "]"
	}
	return base
}

func pyScalarKind(kind paramKind) string {
	switch kind {
	case kindInt64:
		return "int"
	case kindFloat64:
		return "float"
	case kindBool:
		return "bool"
	default:
		return "str"
	}
}

// pyClassName converts an arbitrary identifier into an ASCII PascalCase class name.
func pyClassName(raw string) string {
	words := splitASCIIWords(raw)
	if len(words) == 0 {
		return "Model"
	}
	var b strings.Builder
	for _, w := range words {
		if w == "" {
			continue
		}
		b.WriteByte(byte(unicode.ToUpper(rune(w[0]))))
		b.WriteString(w[1:])
	}
	out := b.String()
	if out == "" {
		return "Model"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "Model" + out
	}
	if pyKeywords[out] {
		out += "Model"
	}
	return out
}

// pySnake converts an arbitrary identifier into an ASCII snake_case identifier.
func pySnake(raw, fallback string) string {
	words := splitASCIIWords(raw)
	if len(words) == 0 {
		return fallback
	}
	parts := make([]string, 0, len(words))
	for _, w := range words {
		parts = append(parts, strings.ToLower(w))
	}
	out := strings.Join(parts, "_")
	out = strings.Trim(out, "_")
	if out == "" {
		return fallback
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = fallback + "_" + out
	}
	if pyKeywords[out] {
		out += "_"
	}
	return out
}

func pyEnumMemberName(raw string, used map[string]bool) string {
	words := splitASCIIWords(raw)
	var base string
	if len(words) == 0 {
		base = "VALUE"
	} else {
		parts := make([]string, 0, len(words))
		for _, w := range words {
			parts = append(parts, strings.ToUpper(w))
		}
		base = strings.Join(parts, "_")
	}
	base = strings.Trim(base, "_")
	if base == "" {
		base = "VALUE"
	}
	if base[0] >= '0' && base[0] <= '9' {
		base = "VALUE_" + base
	}
	if pyKeywords[base] {
		base += "_"
	}
	name := base
	for n := 2; used[name]; n++ {
		name = base + "_" + strconv.Itoa(n)
	}
	used[name] = true
	return name
}

// splitASCIIWords splits ASCII words on non-alphanumeric boundaries and
// camelCase/acronym transitions (e.g., "APIErrorBody" -> ["API", "Error", "Body"]).
func splitASCIIWords(raw string) []string {
	var words []string
	var cur []byte
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = cur[:0]
		}
	}
	isASCIIUpper := func(b byte) bool { return b >= 'A' && b <= 'Z' }
	isASCIILower := func(b byte) bool { return b >= 'a' && b <= 'z' }
	isASCIIDigit := func(b byte) bool { return b >= '0' && b <= '9' }

	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRuneInString(raw[i:])
		i += size
		if r > unicode.MaxASCII || !(isASCIIUpper(byte(r)) || isASCIILower(byte(r)) || isASCIIDigit(byte(r))) {
			flush()
			continue
		}
		ch := byte(r)
		if len(cur) > 0 {
			prev := cur[len(cur)-1]
			if isASCIIUpper(ch) && (isASCIILower(prev) || isASCIIDigit(prev)) {
				flush()
			} else if isASCIILower(ch) && len(cur) > 1 && isASCIIUpper(prev) && isASCIIUpper(cur[len(cur)-2]) {
				last := cur[len(cur)-1]
				cur = cur[:len(cur)-1]
				flush()
				cur = append(cur, last)
			}
		}
		cur = append(cur, ch)
	}
	flush()
	return words
}

// pyQuote formats a Python 3 double-quoted string literal, escaping quotes,
// backslashes, control characters, line separators, and bidi override controls.
func pyQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if isUnsafePyLiteralRune(r) {
				if r <= 0xffff {
					fmt.Fprintf(&b, `\u%04x`, r)
				} else {
					fmt.Fprintf(&b, `\U%08x`, r)
				}
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// pyComment sanitizes free-form text so it can only occupy a single comment line.
func pyComment(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' || isUnsafePyLiteralRune(r) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func isUnsafePyLiteralRune(r rune) bool {
	return r < 0x20 ||
		r == 0x7f ||
		(r >= 0x80 && r <= 0x9f) ||
		r == 0x2028 || r == 0x2029 ||
		(r >= 0x202a && r <= 0x202e) ||
		(r >= 0x2066 && r <= 0x2069) ||
		r == utf8.RuneError
}
