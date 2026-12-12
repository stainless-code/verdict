package config

import (
	"github.com/stainless-code/verdict/internal/core"
)

func defaultsValues(d *ResolvedDefaults) []core.ConfigValue {
	get := func(key string) FieldOrigin { return d.Origins[key] }
	values := d.Values
	out := []core.ConfigValue{
		{Key: keyPanel, Value: values.Panel, Layer: get(keyPanel).Layer, Source: get(keyPanel).Source},
		{Key: keyBudgetUSD, Value: values.BudgetUSD, Layer: get(keyBudgetUSD).Layer, Source: get(keyBudgetUSD).Source},
		{Key: keyMaxBytes, Value: values.MaxBytes, Layer: get(keyMaxBytes).Layer, Source: get(keyMaxBytes).Source},
		{Key: keyChunk, Value: values.Chunk, Layer: get(keyChunk).Layer, Source: get(keyChunk).Source},
		{Key: keyFinders, Value: values.Finders, Layer: get(keyFinders).Layer, Source: get(keyFinders).Source},
		{Key: keyKBMinJudged, Value: values.KBMinJudged, Layer: get(keyKBMinJudged).Layer, Source: get(keyKBMinJudged).Source},
		{Key: keyKBMaxFPRate, Value: values.KBMaxFPRate, Layer: get(keyKBMaxFPRate).Layer, Source: get(keyKBMaxFPRate).Source},
		{Key: keyEffort, Value: values.Effort, Layer: get(keyEffort).Layer, Source: get(keyEffort).Source},
		{Key: keyDisplayFloor, Value: values.DisplayMinSeverity, Layer: get(keyDisplayFloor).Layer, Source: get(keyDisplayFloor).Source},
		{Key: keyPostFloor, Value: values.PostMinSeverity, Layer: get(keyPostFloor).Layer, Source: get(keyPostFloor).Source},
	}
	if values.KBMaxChars != nil {
		out = append(out, core.ConfigValue{
			Key: keyKBMaxChars, Value: values.KBMaxChars,
			Layer: get(keyKBMaxChars).Layer, Source: get(keyKBMaxChars).Source,
		})
	}
	if values.Budget != "" {
		out = append(out, core.ConfigValue{
			Key: keyBudget, Value: values.Budget,
			Layer: get(keyBudget).Layer, Source: get(keyBudget).Source,
		})
	}
	if values.SensitivePaths != nil {
		out = append(out, core.ConfigValue{
			Key: keySensitivePaths, Value: values.SensitivePaths,
			Layer: get(keySensitivePaths).Layer, Source: get(keySensitivePaths).Source,
		})
	}
	return out
}

func shadowValues(shadowed []ShadowedValue) []core.ConfigValue {
	out := make([]core.ConfigValue, 0, len(shadowed))
	for _, s := range shadowed {
		out = append(out, core.ConfigValue{Key: s.Key, Value: s.Value, Layer: s.Layer, Source: s.Source})
	}
	return out
}

func resolvedFiles(resolved *Resolved) []core.ConfigFile {
	out := make([]core.ConfigFile, 0, len(resolved.Files))
	for i := range resolved.Files {
		file := &resolved.Files[i]
		out = append(out, core.ConfigFile{
			Path:     file.Path,
			OldPath:  file.OldPath,
			Scopes:   file.Scopes,
			Values:   defaultsValues(&file.Defaults),
			Shadowed: shadowValues(file.Defaults.Shadowed),
		})
	}
	return out
}
