package audit

import "sort"

// ToSARIF renders a report as SARIF 2.1.0, the format CI annotations consume.
func ToSARIF(r *Report) map[string]any {
	results := make([]any, 0, len(r.Findings))
	seen := map[string]bool{}
	for _, f := range r.Findings {
		seen[f.Rule] = true
		level := "warning"
		if f.Severity == SevError {
			level = "error"
		}
		results = append(results, map[string]any{
			"ruleId": f.Rule,
			"level":  level,
			"message": map[string]any{
				"text": f.Message,
			},
			"locations": []any{map[string]any{
				"physicalLocation": map[string]any{
					"artifactLocation": map[string]any{"uri": f.File},
					"region":           map[string]any{"startLine": f.Line},
				},
			}},
		})
	}

	if r.TypedError != "" {
		seen["TYPED_LOAD"] = true
		uri := "."
		if len(r.Findings) > 0 {
			uri = r.Findings[0].File
		}
		results = append(results, map[string]any{
			"ruleId": "TYPED_LOAD",
			"level":  "error",
			"message": map[string]any{
				"text": r.TypedError,
			},
			"locations": []any{map[string]any{
				"physicalLocation": map[string]any{
					"artifactLocation": map[string]any{"uri": uri},
					"region":           map[string]any{"startLine": 1},
				},
			}},
		})
	}

	summaries := map[string]string{}
	for _, d := range Rules {
		summaries[d.ID] = d.Summary
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ruleDocs := make([]any, 0, len(ids))
	for _, id := range ids {
		summary := summaries[id]
		if summary == "" {
			summary = id
		}
		ruleDocs = append(ruleDocs, map[string]any{
			"id":               id,
			"shortDescription": map[string]any{"text": summary},
		})
	}

	run := map[string]any{
		"tool": map[string]any{
			"driver": map[string]any{
				"name":           "gorail",
				"informationUri": "https://github.com/benoitpetit/gorail",
				"rules":          ruleDocs,
			},
		},
		"results": results,
	}
	if r.TypedError != "" {
		run["properties"] = map[string]any{"typed_error": r.TypedError}
	}
	return map[string]any{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"version": "2.1.0",
		"runs":    []any{run},
	}
}
