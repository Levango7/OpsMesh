package aiops

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The P1 self-heal guard needs to know whether every transaction a replica has
// already retrieved from its source is executed locally. Comparing the raw
// strings is wrong for two real reasons:
//
//   - SHOW REPLICA STATUS wraps long GTID sets onto continuation lines;
//   - gtid_executed also contains the replica's own local transactions (system
//     setup, local bookkeeping), so retrieved is a subset, not an equal string.
//
// gtidSetSubset implements the same relation MySQL's GTID_SUBSET() answers,
// without a SQL round trip. Malformed input returns false: the guard must not
// claim "no backlog" on text it could not verify.

var gtidUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type gtidInterval struct {
	start int64
	end   int64
}

func parseGTIDSet(raw string) (map[string][]gtidInterval, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	out := make(map[string][]gtidInterval)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false
		}
		uuidRaw, rest, ok := strings.Cut(part, ":")
		if !ok {
			return nil, false
		}
		uuid := strings.ToLower(strings.TrimSpace(uuidRaw))
		if !gtidUUIDPattern.MatchString(uuid) {
			// Tagged GTIDs (uuid:tag:interval) and malformed input are refused
			// rather than guessed; the caller stays conservative.
			return nil, false
		}
		tokens := strings.Split(rest, ":")
		if len(tokens) == 0 {
			return nil, false
		}
		for _, token := range tokens {
			token = strings.TrimSpace(token)
			if token == "" {
				return nil, false
			}
			startRaw, endRaw := token, token
			if strings.Contains(token, "-") {
				startRaw, endRaw, ok = strings.Cut(token, "-")
				if !ok {
					return nil, false
				}
			}
			start, errStart := strconv.ParseInt(strings.TrimSpace(startRaw), 10, 64)
			end, errEnd := strconv.ParseInt(strings.TrimSpace(endRaw), 10, 64)
			if errStart != nil || errEnd != nil || start < 1 || end < start {
				return nil, false
			}
			out[uuid] = append(out[uuid], gtidInterval{start: start, end: end})
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func mergeGTIDIntervals(intervals []gtidInterval) []gtidInterval {
	if len(intervals) == 0 {
		return nil
	}
	merged := append([]gtidInterval(nil), intervals...)
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].start != merged[j].start {
			return merged[i].start < merged[j].start
		}
		return merged[i].end < merged[j].end
	})
	out := merged[:1]
	for _, next := range merged[1:] {
		last := &out[len(out)-1]
		if next.start <= last.end+1 {
			if next.end > last.end {
				last.end = next.end
			}
			continue
		}
		out = append(out, next)
	}
	return out
}

// gtidIntervalCovered reports whether want is fully covered by merged
// (non-overlapping, sorted, coalesced) intervals.
func gtidIntervalCovered(merged []gtidInterval, want gtidInterval) bool {
	next := want.start
	for _, have := range merged {
		if have.end < next {
			continue
		}
		if have.start > next {
			return false
		}
		if have.end >= want.end {
			return true
		}
		next = have.end + 1
	}
	return false
}

func gtidSetSubset(subset, superset string) bool {
	sub, ok := parseGTIDSet(subset)
	if !ok {
		return false
	}
	sup, ok := parseGTIDSet(superset)
	if !ok {
		return false
	}
	for uuid, intervals := range sub {
		have, found := sup[uuid]
		if !found {
			return false
		}
		merged := mergeGTIDIntervals(have)
		for _, want := range intervals {
			if !gtidIntervalCovered(merged, want) {
				return false
			}
		}
	}
	return true
}
