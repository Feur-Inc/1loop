// SPDX-License-Identifier: MPL-2.0

package extensions

// npm version ranges ("^2.0.0", "~1.4", ">=1.2 <3", "1.x || 2.x"), as a
// marketplace may write them. Prereleases are only taken when named exactly.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type npmVersion [3]int

func (version npmVersion) less(other npmVersion) bool {
	for i := range version {
		if version[i] != other[i] {
			return version[i] < other[i]
		}
	}
	return false
}

var (
	releaseVersion = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
	rangeSpace     = regexp.MustCompile(`([<>=^~])\s+`)
	rangePart      = regexp.MustCompile(`^(\^|~|>=|<=|>|<|=)?v?(\d+|[xX*])(?:\.(\d+|[xX*]))?(?:\.(\d+|[xX*]))?$`)
)

// newestIn is the newest of versions in the range.
func newestIn(wanted string, versions []string) (string, error) {
	best, bestVersion := "", npmVersion{}
	alternatives := [][][2]npmVersion{}
	for _, alternative := range strings.Split(wanted, "||") {
		var bounds [][2]npmVersion
		for _, part := range strings.Fields(rangeSpace.ReplaceAllString(alternative, "$1")) {
			match := rangePart.FindStringSubmatch(part)
			if match == nil {
				return "", fmt.Errorf("the version %q cannot be read", wanted)
			}
			low, high := rangeBounds(match[1], match[2:])
			bounds = append(bounds, [2]npmVersion{low, high})
		}
		alternatives = append(alternatives, bounds)
	}
	for _, name := range versions {
		match := releaseVersion.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		var version npmVersion
		for i := range version {
			version[i], _ = strconv.Atoi(match[i+1])
		}
		if best != "" && !bestVersion.less(version) {
			continue
		}
		for _, bounds := range alternatives {
			in := true
			for _, bound := range bounds {
				in = in && !version.less(bound[0]) && version.less(bound[1])
			}
			if in {
				best, bestVersion = name, version
				break
			}
		}
	}
	if best == "" {
		return "", fmt.Errorf("no version is in %q", wanted)
	}
	return best, nil
}

// rangeBounds is a comparator as [low, high[.
func rangeBounds(operator string, parts []string) (low, high npmVersion) {
	given := 0
	for i, part := range parts {
		number, err := strconv.Atoi(part)
		if err != nil { // missing, or an x
			break
		}
		low[i] = number
		given++
	}
	end := npmVersion{1 << 30}
	if given == 0 {
		return low, end
	}
	after := func(at int) (next npmVersion) { // the first version with a greater number at this place
		copy(next[:at+1], low[:at+1])
		next[at]++
		return next
	}
	same := after(given - 1)
	switch operator {
	case "^":
		at := 0
		for at < given-1 && low[at] == 0 {
			at++
		}
		return low, after(at)
	case "~":
		return low, after(min(given-1, 1))
	case ">=":
		return low, end
	case ">":
		return same, end
	case "<":
		return npmVersion{}, low
	case "<=":
		return npmVersion{}, same
	}
	return low, same
}
