package bindcore

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrNoFragment reports a fragment render of a route whose own handler owns the
// response, so there is no page component the route tree could render alone.
var ErrNoFragment = errors.New("route is served by its own handler and renders no fragment")

// NoFragment wraps [ErrNoFragment] with the route the path matched.
func NoFragment(pattern string) error {
	return fmt.Errorf("%w: %s", ErrNoFragment, pattern)
}

// FragmentTarget is a fragment render's path, matched against a route tree.
type FragmentTarget struct {
	// Index is the matched entry of the path list.
	Index int
	// Names and Values are the wildcards the matched pattern binds, in pattern
	// order.
	Names  []string
	Values []string
	// RequestURI is the path and query a request for the target carries.
	RequestURI string
}

// MatchFragment parses target, a path with an optional query, and finds the
// entry of paths that net/http's ServeMux would choose for a GET of it. Each
// path is a route pattern without its method, in net/http spelling: a {name}
// segment binds one non-empty element, a trailing {name...} binds the rest,
// and "/" is the tree root alone.
//
// A route tree has no two patterns matching the same requests, so the most
// specific match is found by comparing segment kinds left to right: a literal
// beats a wildcard, which beats a catch-all.
//
// No match is a 404, and a target that is not an absolute path a 400, both as
// the Problem errors every transport writes.
func MatchFragment(paths []string, target string) (FragmentTarget, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.EscapedPath(), "/") {
		return FragmentTarget{}, BadRequest(Problem{Code: "invalid_fragment_path",
			Message: "a fragment path must be an absolute path with an optional query"})
	}
	elements := strings.Split(u.EscapedPath()[1:], "/")
	for i, element := range elements {
		unescaped, err := url.PathUnescape(element)
		if err != nil {
			return FragmentTarget{}, BadRequest(Problem{Code: "invalid_fragment_path",
				Message: "a fragment path must be an absolute path with an optional query"})
		}
		elements[i] = unescaped
	}
	best, bestRank := -1, []int(nil)
	var bestNames, bestValues []string
	for index, pattern := range paths {
		names, values, rank, ok := matchPattern(pattern, elements)
		if !ok {
			continue
		}
		if best < 0 || rankAbove(rank, bestRank) {
			best, bestRank, bestNames, bestValues = index, rank, names, values
		}
	}
	if best < 0 {
		return FragmentTarget{}, NotFound(Problem{Code: "not_found", Message: "no route matches " + u.Path})
	}
	return FragmentTarget{Index: best, Names: bestNames, Values: bestValues, RequestURI: u.RequestURI()}, nil
}

// Segment ranks, highest most specific.
const (
	rankCatchAll = iota
	rankWildcard
	rankLiteral
)

func matchPattern(pattern string, elements []string) (names, values []string, rank []int, ok bool) {
	if pattern == "/" {
		return nil, nil, []int{rankLiteral}, len(elements) == 1 && elements[0] == ""
	}
	segments := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	for i, segment := range segments {
		if name, isWildcard := strings.CutPrefix(segment, "{"); isWildcard {
			name = strings.TrimSuffix(name, "}")
			if rest, catchAll := strings.CutSuffix(name, "..."); catchAll {
				if len(elements) < i+1 {
					return nil, nil, nil, false
				}
				names = append(names, rest)
				values = append(values, strings.Join(elements[i:], "/"))
				rank = append(rank, rankCatchAll)
				return names, values, rank, true
			}
			if i >= len(elements) || elements[i] == "" {
				return nil, nil, nil, false
			}
			names = append(names, name)
			values = append(values, elements[i])
			rank = append(rank, rankWildcard)
			continue
		}
		if i >= len(elements) || elements[i] != segment {
			return nil, nil, nil, false
		}
		rank = append(rank, rankLiteral)
	}
	if len(elements) != len(segments) {
		return nil, nil, nil, false
	}
	return names, values, rank, true
}

func rankAbove(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return len(a) > len(b)
}
