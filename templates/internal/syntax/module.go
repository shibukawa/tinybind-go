package syntax

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// RootDeclaration registers one format-specific declaration with the shared
// root driver.
type RootDeclaration struct {
	Keyword      string
	NodeType     string
	OutputPrefix string
	Context      string
	Parser       FormatParser
	// Names states what this format needs from a declaration name. The zero
	// value asks for nothing, which is what a format wants when every generated
	// identifier is composed rather than copied.
	Names NameRule
}

// NameRule is the per-format declaration name policy of
// decision:declaration-name-policy. Each field states a fact about what the
// format's emitter does with the name, so the constraint is derived from the
// generated code rather than asserted as a convention.
type NameRule struct {
	// PascalCase requires an uppercase initial, exported or not. HTML sets it
	// because in markup an element whose tag name starts uppercase is the
	// component-call syntax: a lowercase component could never be called, and
	// would collide with a standard element.
	PascalCase bool
	// ExportedNameIsGo says the public generated identifier is the declaration
	// name itself, so an exported declaration needs an exported name. A format
	// that composes its public name instead leaves this off.
	ExportedNameIsGo bool
	// PrivateNameIsGo says the private generated identifier is also the name
	// itself, so an unexported declaration needs an unexported name. A format
	// that prefixes its private name leaves this off, and may then keep an
	// uppercase name on a private declaration.
	PrivateNameIsGo bool
}

// check validates one declaration name against the policy.
func (r NameRule) check(keyword, name string, exported bool) error {
	if r.PascalCase {
		if err := requirePascalCase(name); err != nil {
			return err
		}
	}
	// An export keyword that emitted an unexported function would be the silent
	// no-op this generator rejects everywhere else.
	if exported && r.ExportedNameIsGo && !startsUpper(name) {
		return fmt.Errorf("%s %s is declared export but its name is unexported; capitalize it or drop export", keyword, name)
	}
	// The mirror case: without the keyword the name would still emit a public
	// function, so the missing keyword would be the thing doing nothing.
	if !exported && r.PrivateNameIsGo && startsUpper(name) {
		return fmt.Errorf("%s %s has an exported name; write %q or lowercase it", keyword, name, "export "+keyword+" "+name)
	}
	return nil
}

// ParseModule parses standard declarations plus the registered format roots.
func ParseModule(filename, source string, roots []RootDeclaration) (*Module, error) {
	rootByKeyword := make(map[string]RootDeclaration, len(roots))
	for _, root := range roots {
		if root.Keyword == "" || root.NodeType == "" || root.Context == "" || root.Parser == nil {
			return nil, fmt.Errorf("invalid root declaration registration")
		}
		if _, exists := rootByKeyword[root.Keyword]; exists {
			return nil, fmt.Errorf("duplicate root declaration %q", root.Keyword)
		}
		rootByKeyword[root.Keyword] = root
	}
	p := &moduleParser{filename: filename, source: source, roots: rootByKeyword}
	return p.parse()
}

type moduleParser struct {
	filename string
	source   string
	pos      int
	roots    map[string]RootDeclaration
	comments commentSet
}

func (p *moduleParser) parse() (*Module, error) {
	module := &Module{Pos: Position{Line: 1, Col: 1}, Declarations: []Declaration{}}
	// pending collects the annotation lines read since the last declaration.
	var pending []Annotation
	for {
		if err := p.skipSpaceAndComments(); err != nil {
			return nil, err
		}
		if p.eof() {
			if len(pending) > 0 {
				return nil, p.errAt(p.pos, "annotation is not attached to a declaration")
			}
			module.Comments = p.comments.sorted()
			return module, nil
		}
		if p.source[p.pos] == '@' {
			annotation, err := p.parseAnnotation()
			if err != nil {
				return nil, err
			}
			for _, existing := range pending {
				if existing.Name == annotation.Name {
					return nil, p.errAt(p.pos, "duplicate annotation @"+annotation.Name)
				}
			}
			pending = append(pending, annotation)
			continue
		}
		start := p.pos
		keyword, err := p.identifier()
		if err != nil {
			return nil, err
		}
		if len(pending) > 0 {
			// Only a template declaration carries annotations today, and
			// dropping them silently would read as enabled behavior.
			if _, isRoot := p.roots[keyword]; keyword != "export" && !isRoot {
				return nil, p.errAt(start, "annotation cannot precede a "+keyword+" declaration")
			}
		}
		switch keyword {
		case "package", "module":
			if module.Package != nil {
				return nil, p.errAt(start, "package or module may only be declared once")
			}
			name, err := p.qualifiedName()
			if err != nil {
				return nil, err
			}
			module.Package = &PackageDecl{Kind: "template:" + keyword, Pos: positionAt(p.source, start), Name: name}
			p.optionalSemicolon()
		case "messages":
			// One per file, because the scope is a property of the file rather
			// than of a declaration. See .knowledge
			// requirement:message-scope-declaration declaration_site.
			if module.Messages != nil {
				return nil, p.errAt(start, "messages may only be declared once")
			}
			name, err := p.qualifiedName()
			if err != nil {
				return nil, err
			}
			module.Messages = &MessagesDecl{Kind: "template:messages", Pos: positionAt(p.source, start), Name: name}
			p.optionalSemicolon()
		case "import":
			path, err := p.stringLiteral()
			if err != nil {
				return nil, err
			}
			p.skipSpaceAndComments()
			alias := ""
			if p.peekIdentifier() == "as" {
				_, _ = p.identifier()
				alias, err = p.identifier()
				if err != nil {
					return nil, err
				}
			}
			module.Imports = append(module.Imports, ImportDecl{Pos: positionAt(p.source, start), Path: path, Alias: alias})
			p.optionalSemicolon()
		case "type", "record":
			decl, err := p.parseTypeDecl(start)
			if err != nil {
				return nil, err
			}
			module.Declarations = append(module.Declarations, decl)
		case "enum":
			decl, err := p.parseEnumDecl(start)
			if err != nil {
				return nil, err
			}
			module.Declarations = append(module.Declarations, decl)
		case "load":
			decl, err := p.parseLoadDecl(start)
			if err != nil {
				return nil, err
			}
			module.Declarations = append(module.Declarations, decl)
		case "external":
			decl, err := p.parseExternalDecl(start)
			if err != nil {
				return nil, err
			}
			module.Declarations = append(module.Declarations, decl)
		case "export":
			rootKeyword, err := p.identifier()
			if err != nil {
				return nil, err
			}
			root, ok := p.roots[rootKeyword]
			if !ok {
				return nil, p.errAt(start, "unsupported exported declaration "+strconv.Quote(rootKeyword))
			}
			decl, err := p.parseTemplateDecl(root, true, start, pending)
			if err != nil {
				return nil, err
			}
			module.Declarations = append(module.Declarations, decl)
		default:
			root, ok := p.roots[keyword]
			if !ok {
				return nil, p.errAt(start, "unknown root declaration "+strconv.Quote(keyword))
			}
			decl, err := p.parseTemplateDecl(root, false, start, pending)
			if err != nil {
				return nil, err
			}
			module.Declarations = append(module.Declarations, decl)
		}
		pending = nil
	}
}

// parseAnnotation reads one `@name(key: "value", ...)` line. Values are string
// literals so every annotation argument is validated by the format that owns
// the name, with a position to report against.
func (p *moduleParser) parseAnnotation() (Annotation, error) {
	start := p.pos
	p.pos++
	name, err := p.identifier()
	if err != nil {
		return Annotation{}, err
	}
	if err := requireLowerCamel(name); err != nil {
		return Annotation{}, p.errAt(p.pos-len(name), err.Error())
	}
	annotation := Annotation{Pos: positionAt(p.source, start), Name: name}
	if !p.accept('(') {
		return annotation, nil
	}
	if p.accept(')') {
		return annotation, nil
	}
	for {
		p.skipSpaceAndComments()
		argStart := p.pos
		argName, err := p.identifier()
		if err != nil {
			return Annotation{}, err
		}
		if err := requireLowerCamel(argName); err != nil {
			return Annotation{}, p.errAt(p.pos-len(argName), err.Error())
		}
		if err := p.expect(':'); err != nil {
			return Annotation{}, err
		}
		value, err := p.stringLiteral()
		if err != nil {
			return Annotation{}, err
		}
		for _, existing := range annotation.Args {
			if existing.Name == argName {
				return Annotation{}, p.errAt(argStart, "duplicate annotation argument "+argName)
			}
		}
		annotation.Args = append(annotation.Args, AnnotationArg{Pos: positionAt(p.source, argStart), Name: argName, Value: value})
		if p.accept(')') {
			return annotation, nil
		}
		if err := p.expect(','); err != nil {
			return Annotation{}, err
		}
	}
}

func (p *moduleParser) parseTypeDecl(start int) (*TypeDecl, error) {
	name, err := p.identifier()
	if err != nil {
		return nil, err
	}
	if err := requirePascalCase(name); err != nil {
		return nil, p.errAt(p.pos-len(name), err.Error())
	}
	if err := p.expect('{'); err != nil {
		return nil, err
	}
	decl := &TypeDecl{Kind: "template:type", Pos: positionAt(p.source, start), Name: name}
	for {
		if err := p.skipSpaceAndComments(); err != nil {
			return nil, err
		}
		if p.accept('}') {
			break
		}
		fieldStart := p.pos
		fieldName, err := p.identifier()
		if err != nil {
			return nil, err
		}
		if err := requireLowerCamel(fieldName); err != nil {
			return nil, p.errAt(p.pos-len(fieldName), err.Error())
		}
		if err := p.expect(':'); err != nil {
			return nil, err
		}
		typeRef, err := p.parseTypeRef()
		if err != nil {
			return nil, err
		}
		decl.Fields = append(decl.Fields, Field{Pos: positionAt(p.source, fieldStart), Name: fieldName, Type: typeRef})
		p.acceptSeparator()
	}
	p.optionalSemicolon()
	return decl, nil
}

func (p *moduleParser) parseEnumDecl(start int) (*EnumDecl, error) {
	name, err := p.identifier()
	if err != nil {
		return nil, err
	}
	if err := requirePascalCase(name); err != nil {
		return nil, p.errAt(p.pos-len(name), err.Error())
	}
	if err := p.expect('{'); err != nil {
		return nil, err
	}
	decl := &EnumDecl{Kind: "template:enum", Pos: positionAt(p.source, start), Name: name}
	for {
		if err := p.skipSpaceAndComments(); err != nil {
			return nil, err
		}
		if p.accept('}') {
			break
		}
		memberStart := p.pos
		member, err := p.identifier()
		if err != nil {
			return nil, err
		}
		if err := requirePascalCase(member); err != nil {
			return nil, p.errAt(p.pos-len(member), err.Error())
		}
		decl.Members = append(decl.Members, EnumMember{Pos: positionAt(p.source, memberStart), Name: member})
		p.acceptSeparator()
	}
	p.optionalSemicolon()
	return decl, nil
}

func (p *moduleParser) parseExternalDecl(start int) (*ExternalDecl, error) {
	// An external name must be PascalCase, so a lowercase `async` or `live` here
	// can only be the modifier.
	async := p.peekIdentifier() == "async"
	if async {
		if _, err := p.identifier(); err != nil {
			return nil, err
		}
	}
	live := p.peekIdentifier() == "live"
	if live {
		if _, err := p.identifier(); err != nil {
			return nil, err
		}
		if async {
			return nil, p.errAt(start, "external cannot be both async and live; a live source already reports failures per delivery")
		}
	}
	name, err := p.identifier()
	if err != nil {
		return nil, err
	}
	if err := requirePascalCase(name); err != nil {
		return nil, p.errAt(p.pos-len(name), err.Error())
	}
	params, err := p.parseParameters()
	if err != nil {
		return nil, err
	}
	// A missing result type is the declaration a check directive calls: the
	// function answers with an error or it answers with nothing, so there is no
	// type to name. Result stays zero, and every format reads an empty Name as
	// "no result" rather than as a type it failed to resolve.
	var result TypeRef
	if p.accept(':') {
		if result, err = p.parseTypeRef(); err != nil {
			return nil, err
		}
	} else if async || live {
		return nil, p.errAt(start, "external "+name+" must declare a result type; a call with no result is checked rather than awaited, and a check has no async form because a boundary's failure lands after the response is committed")
	}
	p.optionalSemicolon()
	return &ExternalDecl{Kind: "template:external", Pos: positionAt(p.source, start), Name: name, Async: async, Live: live, Parameters: params, Result: result}, nil
}

// parseLoadDecl reads `load name = alias.Func(field: expr, ...)`, or
// `load name? = ...` for a load whose value may be absent.
//
// Arguments are named rather than positional because each one sets a field of
// the callee's input struct, and a struct literal is keyed: a positional list
// would make the template depend on the order fields happen to be declared in.
func (p *moduleParser) parseLoadDecl(start int) (*LoadDecl, error) {
	nameStart := p.pos
	name, err := p.identifier()
	if err != nil {
		return nil, err
	}
	if err := requireLowerCamel(name); err != nil {
		return nil, p.errAt(nameStart, "load name "+err.Error())
	}
	// The marker is written against the name, as a type's is against the type:
	// `viewer?` is the binding that may be absent.
	optional := p.accept('?')
	if err := p.expect('='); err != nil {
		return nil, err
	}
	p.skipSpaceAndComments()
	callStart := p.pos
	callee, err := p.qualifiedName()
	if err != nil {
		return nil, err
	}
	pkg, function, qualified := strings.Cut(callee, ".")
	if !qualified || strings.Contains(function, ".") {
		return nil, p.errAt(callStart, "load "+name+" must call a function of an imported package, written alias.Function; "+
			"a function of this package is an external instead")
	}
	if !startsUpper(function) {
		return nil, p.errAt(callStart, "load "+name+" calls "+callee+", which is not exported")
	}
	decl := &LoadDecl{Kind: "template:load", Pos: positionAt(p.source, start), Name: name,
		Package: pkg, Function: function, CallPos: positionAt(p.source, callStart), Optional: optional}
	if err := p.expect('('); err != nil {
		return nil, err
	}
	if p.accept(')') {
		p.optionalSemicolon()
		return decl, nil
	}
	seen := map[string]bool{}
	for {
		p.skipSpaceAndComments()
		argStart := p.pos
		// A trailing comma before the parenthesis is allowed, as in a Go call.
		if len(decl.Args) > 0 && p.accept(')') {
			break
		}
		field, err := p.identifier()
		if err != nil {
			return nil, p.errAt(argStart, "load arguments are named, as in "+callee+"(id: id)")
		}
		if err := p.expect(':'); err != nil {
			return nil, p.errAt(argStart, "load arguments are named, as in "+callee+"(id: id)")
		}
		if seen[field] {
			return nil, p.errAt(argStart, "load "+name+" sets "+field+" twice")
		}
		seen[field] = true
		p.skipSpaceAndComments()
		valueStart := p.pos
		end, err := p.argumentEnd()
		if err != nil {
			return nil, err
		}
		text := strings.TrimRight(p.source[valueStart:end], " \t\r\n")
		if text == "" {
			return nil, p.errAt(valueStart, "load argument "+field+" needs a value")
		}
		value, err := ParseExpressionAt(p.filename, text, valueStart, positionAt(p.source, valueStart))
		if err != nil {
			return nil, err
		}
		decl.Args = append(decl.Args, LoadArg{Pos: positionAt(p.source, argStart), Name: field, Value: value})
		p.pos = end
		if p.accept(')') {
			break
		}
		if err := p.expect(','); err != nil {
			return nil, err
		}
	}
	p.optionalSemicolon()
	return decl, nil
}

// argumentEnd finds the offset of the comma or closing parenthesis that ends
// the expression starting at the current position, skipping anything nested in
// brackets or quotes.
func (p *moduleParser) argumentEnd() (int, error) {
	depth := 0
	quote := byte(0)
	for i := p.pos; i < len(p.source); i++ {
		c := p.source[i]
		if quote != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '(', '[':
			depth++
		case ']':
			depth--
		case ')':
			if depth == 0 {
				return i, nil
			}
			depth--
		case ',':
			if depth == 0 {
				return i, nil
			}
		}
	}
	return 0, p.errAt(p.pos, "unterminated load argument list")
}

func (p *moduleParser) parseTemplateDecl(root RootDeclaration, exported bool, start int, annotations []Annotation) (*TemplateDecl, error) {
	name, err := p.identifier()
	if err != nil {
		return nil, err
	}
	// What a name has to look like is the format's own question, per
	// decision:declaration-name-policy.
	if err := root.Names.check(root.Keyword, name, exported); err != nil {
		return nil, p.errAt(p.pos-len(name), err.Error())
	}
	params, err := p.parseParameters()
	if err != nil {
		return nil, err
	}
	if err := p.expect(':'); err != nil {
		return nil, err
	}
	output, err := p.parseTypeRef()
	if err != nil {
		return nil, err
	}
	if output.Name != root.OutputPrefix && !strings.HasPrefix(output.Name, root.OutputPrefix+".") {
		return nil, p.errAt(p.pos, fmt.Sprintf("%s declaration requires %s output", root.Keyword, root.OutputPrefix))
	}
	if err := p.expect('{'); err != nil {
		return nil, err
	}
	context := newBodyContext(p.filename, p.source, p.pos, root.Parser)
	body, terminator, err := root.Parser.ParseBody(context, root.Context)
	if err != nil {
		return nil, err
	}
	if terminator == nil || terminator.Kind != TerminatorRoot {
		return nil, p.errAt(context.Offset(), "format parser did not terminate the declaration body")
	}
	p.pos = context.Offset()
	p.optionalSemicolon()
	return &TemplateDecl{Kind: root.NodeType, Pos: positionAt(p.source, start), Exported: exported, Annotations: annotations, Name: name, Parameters: params, Output: output, Body: body}, nil
}

func (p *moduleParser) parseParameters() ([]Parameter, error) {
	if err := p.expect('('); err != nil {
		return nil, err
	}
	var params []Parameter
	if p.accept(')') {
		return params, nil
	}
	for {
		p.skipSpaceAndComments()
		paramStart := p.pos
		name, err := p.identifier()
		if err != nil {
			return nil, err
		}
		if err := requireLowerCamel(name); err != nil {
			return nil, p.errAt(p.pos-len(name), err.Error())
		}
		if err := p.expect(':'); err != nil {
			return nil, err
		}
		typeRef, err := p.parseTypeRef()
		if err != nil {
			return nil, err
		}
		params = append(params, Parameter{Pos: positionAt(p.source, paramStart), Name: name, Type: typeRef})
		if p.accept(')') {
			return params, nil
		}
		if err := p.expect(','); err != nil {
			return nil, err
		}
	}
}

func (p *moduleParser) parseTypeRef() (TypeRef, error) {
	p.skipSpaceAndComments()
	start := p.pos
	// A type name is PascalCase or one of the primitives, so a lowercase
	// `async` here can only be the modifier, exactly as it is on an external
	// declaration.
	if p.peekIdentifier() == "async" {
		if _, err := p.identifier(); err != nil {
			return TypeRef{}, err
		}
		inner, err := p.parseTypeRef()
		if err != nil {
			return TypeRef{}, err
		}
		if inner.Async {
			return TypeRef{}, p.errAt(start, "async cannot modify another async type")
		}
		inner.Async = true
		inner.Pos = positionAt(p.source, start)
		return inner, nil
	}
	if p.accept('[') {
		inner, err := p.parseTypeRef()
		if err != nil {
			return TypeRef{}, err
		}
		if err := p.expect(']'); err != nil {
			return TypeRef{}, err
		}
		if inner.Async {
			// The modifier covers the whole type expression, so there is no
			// array-of-pending form; a per-item wait is an array of records
			// each holding an async field.
			return TypeRef{}, p.errAt(start, "async applies to the whole type; write async [T] rather than [async T]")
		}
		inner.Array = true
		if p.accept('?') {
			inner.Optional = true
		}
		inner.Pos = positionAt(p.source, start)
		return inner, nil
	}
	name, err := p.qualifiedName()
	if err != nil {
		return TypeRef{}, err
	}
	typeRef := TypeRef{Pos: positionAt(p.source, start), Name: name}
	if p.accept('<') {
		for {
			arg, err := p.parseTypeRef()
			if err != nil {
				return TypeRef{}, err
			}
			typeRef.Arguments = append(typeRef.Arguments, arg)
			if p.accept('>') {
				break
			}
			if err := p.expect(','); err != nil {
				return TypeRef{}, err
			}
		}
	}
	if p.accept('[') {
		if err := p.expect(']'); err != nil {
			return TypeRef{}, err
		}
		typeRef.Array = true
	}
	if p.accept('?') {
		typeRef.Optional = true
	}
	return typeRef, nil
}

func (p *moduleParser) skipSpaceAndComments() error {
	for {
		newlines := 0
		for !p.eof() {
			r, size := utf8.DecodeRuneInString(p.source[p.pos:])
			if !unicode.IsSpace(r) {
				break
			}
			if r == '\n' {
				newlines++
			}
			p.pos += size
		}
		start := p.pos
		if strings.HasPrefix(p.source[p.pos:], "//") {
			if end := strings.IndexByte(p.source[p.pos:], '\n'); end >= 0 {
				p.recordComment(start, p.pos+end, false, newlines)
				// Leave the terminating newline for the whitespace scan above,
				// so a blank line after a line comment is counted like one
				// after a block comment and BlankBefore stays comparable.
				p.pos += end
				continue
			}
			p.recordComment(start, len(p.source), false, newlines)
			p.pos = len(p.source)
			return nil
		}
		if strings.HasPrefix(p.source[p.pos:], "/*") {
			end := strings.Index(p.source[p.pos+2:], "*/")
			if end < 0 {
				return p.errAt(p.pos, "unterminated block comment")
			}
			p.pos += end + 4
			p.recordComment(start, p.pos, true, newlines)
			continue
		}
		return nil
	}
}

// recordComment keeps one comment for requirement:template-comment-retention.
// newlines counts the line breaks skipped since the previous content, which is
// what separates a trailing comment from an attached one and an attached one
// from a deliberately detached one.
func (p *moduleParser) recordComment(start, end int, block bool, newlines int) {
	p.comments.add(Comment{
		Pos:         positionAt(p.source, start),
		Text:        p.source[start:end],
		Block:       block,
		Trailing:    hasContentBefore(p.source, start),
		BlankBefore: newlines > 1,
		offset:      start,
	})
}

// hasContentBefore reports that the line holding offset already had something
// on it, which is the whole difference between a comment above a declaration
// and one at the end of its line.
func hasContentBefore(source string, offset int) bool {
	for i := offset - 1; i >= 0; i-- {
		switch source[i] {
		case '\n':
			return false
		case ' ', '\t', '\r':
		default:
			return true
		}
	}
	return false
}

func (p *moduleParser) identifier() (string, error) {
	p.skipSpaceAndComments()
	if p.eof() {
		return "", p.errAt(p.pos, "expected identifier")
	}
	start := p.pos
	r, size := utf8.DecodeRuneInString(p.source[p.pos:])
	if !unicode.IsLetter(r) && r != '_' {
		return "", p.errAt(p.pos, "expected identifier")
	}
	p.pos += size
	for !p.eof() {
		r, size = utf8.DecodeRuneInString(p.source[p.pos:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			break
		}
		p.pos += size
	}
	return p.source[start:p.pos], nil
}

func (p *moduleParser) qualifiedName() (string, error) {
	name, err := p.identifier()
	if err != nil {
		return "", err
	}
	for p.accept('.') {
		part, err := p.identifier()
		if err != nil {
			return "", err
		}
		name += "." + part
	}
	return name, nil
}

func (p *moduleParser) stringLiteral() (string, error) {
	p.skipSpaceAndComments()
	if p.eof() || (p.source[p.pos] != '"' && p.source[p.pos] != '\'') {
		return "", p.errAt(p.pos, "expected string literal")
	}
	start := p.pos
	quote := p.source[p.pos]
	p.pos++
	for !p.eof() {
		c := p.source[p.pos]
		p.pos++
		if c == '\\' && !p.eof() {
			p.pos++
			continue
		}
		if c == quote {
			raw := p.source[start:p.pos]
			if quote == '\'' {
				return raw[1 : len(raw)-1], nil
			}
			value, err := strconv.Unquote(raw)
			if err != nil {
				return "", p.errAt(start, "invalid string literal")
			}
			return value, nil
		}
	}
	return "", p.errAt(start, "unterminated string literal")
}

func (p *moduleParser) expect(want byte) error {
	p.skipSpaceAndComments()
	if p.eof() || p.source[p.pos] != want {
		return p.errAt(p.pos, "expected "+strconv.QuoteRune(rune(want)))
	}
	p.pos++
	return nil
}

func (p *moduleParser) accept(want byte) bool {
	p.skipSpaceAndComments()
	if p.eof() || p.source[p.pos] != want {
		return false
	}
	p.pos++
	return true
}

func (p *moduleParser) optionalSemicolon() { p.accept(';') }

func (p *moduleParser) acceptSeparator() {
	p.skipSpaceAndComments()
	if !p.eof() && (p.source[p.pos] == ',' || p.source[p.pos] == ';') {
		p.pos++
	}
}

func (p *moduleParser) peekIdentifier() string {
	saved := p.pos
	name, _ := p.identifier()
	p.pos = saved
	return name
}

func (p *moduleParser) eof() bool { return p.pos >= len(p.source) }

func (p *moduleParser) errAt(offset int, message string) error {
	return errorAt(p.filename, p.source, offset, message)
}

func requirePascalCase(name string) error {
	if !startsUpper(name) {
		return fmt.Errorf("%q must be PascalCase", name)
	}
	return nil
}

// startsUpper reports Go's own visibility rule for an identifier.
func startsUpper(name string) bool {
	r, _ := utf8.DecodeRuneInString(name)
	return unicode.IsUpper(r)
}

func requireLowerCamel(name string) error {
	r, _ := utf8.DecodeRuneInString(name)
	if !unicode.IsLower(r) {
		return fmt.Errorf("%q must be lowerCamelCase", name)
	}
	return nil
}
