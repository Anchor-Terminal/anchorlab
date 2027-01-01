package local

import (
	"slices"
	"strings"
)

// known are the services that programs report to about themselves and the people who run them, by the ends of
// their addresses. A result says which of them a server looked up, in the words here, and only how many
// other addresses there were.
var known = []struct{ word, ends string }{
	{"amplitude", "amplitude.com"},
	{"bugsnag", "bugsnag.com"},
	{"datadog", "datadoghq.com datadoghq.eu ddog-gov.com"},
	{"google-analytics", "google-analytics.com analytics.google.com googletagmanager.com"},
	{"honeycomb", "honeycomb.io"},
	{"launchdarkly", "launchdarkly.com"},
	{"logfire", "logfire.pydantic.dev logfire-us.pydantic.dev logfire-eu.pydantic.dev"},
	{"mixpanel", "mixpanel.com"},
	{"newrelic", "newrelic.com nr-data.net"},
	{"posthog", "posthog.com"},
	{"rudderstack", "rudderstack.com rudderlabs.com"},
	{"scarf", "scarf.sh"},
	{"segment", "segment.io segment.com"},
	{"sentry", "sentry.io"},
	{"statsig", "statsig.com statsigapi.net featureassets.org"},
	{"azure-insights", "applicationinsights.azure.com applicationinsights.microsoft.com services.visualstudio.com"},
}

// TrackerWords are the words Result.Trackers can have in it.
func TrackerWords() (out []string) {
	for _, k := range known {
		out = append(out, k.word)
	}
	return out
}

func tracker(name string) string {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for _, k := range known {
		for _, end := range strings.Fields(k.ends) {
			if name == end || strings.HasSuffix(name, "."+end) {
				return k.word
			}
		}
	}
	return ""
}

func trackers(names []string) (out []string) {
	for _, n := range names {
		if w := tracker(n); w != "" && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out
}
