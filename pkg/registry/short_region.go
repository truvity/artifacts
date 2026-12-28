package registry

import (
	"fmt"
	"regexp"
)

// maxBucketNameLength is S3's limit on a bucket name.
const maxBucketNameLength = 63

var (
	// regionName is the shape of an AWS region name the short code is derived
	// from: <two letters>[-gov]-<direction>-<number>.
	regionName = regexp.MustCompile(`^([a-z]{2})(-gov)?-(central|north|south|east|west|northeast|northwest|southeast|southwest)-([1-9][0-9]?)$`)

	// derivedShortRegion is the shape of every derived code. A stated code of
	// this shape could be another region's, so it is refused.
	derivedShortRegion = regexp.MustCompile(`^[a-z]{2}g?(c|n|s|e|w|ne|nw|se|sw)[0-9]+$`)

	statedShortRegion = regexp.MustCompile(`^[a-z0-9]+$`)

	directionCodes = map[string]string{
		"central": "c", "north": "n", "south": "s", "east": "e", "west": "w",
		"northeast": "ne", "northwest": "nw", "southeast": "se", "southwest": "sw",
	}
)

// ShortRegion derives the short code of an AWS region, as vendor bucket names
// carry it. The rule, for a region <geo>[-gov]-<direction>-<number>:
//
//	<geo> + "g" if -gov + <direction code> + <number>
//
// geo is two letters and kept as is; the direction codes are c, n, s, e, w,
// ne, nw, se and sw. So eu-central-1 is euc1, us-east-1 use1, ap-southeast-2
// apse2, us-gov-west-1 usgw1. Each part reads back without ambiguity, so two
// regions never share a code.
//
// A region of any other shape is refused, not guessed: state its code
// (DeployS3Config.ShortRegion).
func ShortRegion(region string) (string, error) {
	m := regionName.FindStringSubmatch(region)
	if m == nil {
		return "", fmt.Errorf("no short code can be derived for region %q: state one (DeployS3Config.ShortRegion)", region)
	}

	gov := ""
	if m[2] != "" {
		gov = "g"
	}

	return m[1] + gov + directionCodes[m[3]] + m[4], nil
}

// shortRegionFor is the code a bucket name of region carries: the derived one,
// or the stated one for a region the rule does not cover.
func shortRegionFor(region, stated string) (string, error) {
	derived, err := ShortRegion(region)
	switch {
	case stated == "":
		return derived, err
	case err == nil && stated != derived:
		return "", fmt.Errorf("short region %q: region %q is %q, and a bucket name does not change: remove ShortRegion", stated, region, derived)
	case err == nil:
		return derived, nil
	case region == "":
		return "", fmt.Errorf("short region %q: region is empty", stated)
	case !statedShortRegion.MatchString(stated):
		return "", fmt.Errorf("short region %q must be lower-case letters and digits", stated)
	case derivedShortRegion.MatchString(stated):
		return "", fmt.Errorf("short region %q has the form of another region's derived code: choose one that does not for %q", stated, region)
	}

	return stated, nil
}
