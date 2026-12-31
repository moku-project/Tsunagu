package repository

import (
	"encoding/json"
	"strings"

	"tsunagu/backend/internal/contenttype"
)

type ParsedExtension struct {
	Name        string
	PackageName string
	ApkURL      string
	JarURL      string
	IconURL     string
	VersionName string
	Lang        string
	ContentType string
	IsNsfw      bool
	Sources     []ParsedSource
}

// ParsedSource is one source an extension provides, under the ID Mihon backups use.
type ParsedSource struct {
	ID   int64
	Name string
	Lang string
}

// The JSON tags read index.json, the same message as index.pb in protobuf's JSON form.
type repoIndex struct {
	Name             string         `json:"name"`
	BadgeLabel       string         `json:"badgeLabel"`
	SigningKey       string         `json:"signingKey"`
	Contact          contact        `json:"contact"`
	ExtensionList    *extensionList `json:"extensionList"`
	ExtensionListURL string         `json:"extensionListUrl"`
}

type contact struct {
	Website string `json:"website"`
	Discord string `json:"discord"`
}

type extensionList struct {
	Extensions []extension `json:"extensions"`
}

type extension struct {
	Name           string         `json:"name"`
	PackageName    string         `json:"packageName"`
	Resources      resources      `json:"resources"`
	ExtensionLib   string         `json:"extensionLib"`
	VersionCode    int64          `json:"versionCode,string"`
	VersionName    string         `json:"versionName"`
	ContentWarning contentWarning `json:"contentWarning"`
	Sources        []source       `json:"sources"`
}

type resources struct {
	ApkURL  string `json:"apkUrl"`
	IconURL string `json:"iconUrl"`
	JarURL  string `json:"jarUrl"`
}

type source struct {
	ID         int64    `json:"id,string"`
	Name       string   `json:"name"`
	Language   string   `json:"language"`
	HomeURL    string   `json:"homeUrl"`
	MirrorURLs []string `json:"mirrorUrls"`
	Message    string   `json:"message"`
}

type contentWarning int32

// Only NSFW marks an extension adult; mixed sources like MangaDex are not.
const (
	contentSafe  contentWarning = 1
	contentMixed contentWarning = 2
	contentNSFW  contentWarning = 3
)

func (c *contentWarning) UnmarshalJSON(b []byte) error {
	var name string
	if err := json.Unmarshal(b, &name); err != nil {
		var n int32
		if err := json.Unmarshal(b, &n); err != nil {
			return err
		}
		*c = contentWarning(n)
		return nil
	}
	*c = map[string]contentWarning{"CONTENT_WARNING_SAFE": contentSafe, "CONTENT_WARNING_MIXED": contentMixed, "CONTENT_WARNING_NSFW": contentNSFW}[name]
	return nil
}

type legacyRepoExtension struct {
	Name    string         `json:"name"`
	Pkg     string         `json:"pkg"`
	Apk     string         `json:"apk"`
	Lang    string         `json:"lang"`
	Version string         `json:"version"`
	Sources []legacySource `json:"sources"`
}

type legacySource struct {
	ID   json.Number `json:"id"`
	Name string      `json:"name"`
	Lang string      `json:"lang"`
}

type novelRepoEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Site    string `json:"site"`
	Lang    string `json:"lang"`
	Version string `json:"version"`
	URL     string `json:"url"`
	IconURL string `json:"iconUrl"`
}

var langNormalizationMap = map[string]string{
	"english":          "en",
	"français":         "fr",
	"العربية":          "ar",
	"中文":               "zh",
	"汉语":               "zh",
	"漢語":               "zh",
	"bahasa indonesia": "id",
	"日本語":              "ja",
	"조선말":              "ko",
	"한국어":              "ko",
	"polski":           "pl",
	"português":        "pt",
	"русский":          "ru",
	"español":          "es",
	"ไทย":              "th",
	"türkçe":           "tr",
	"українська":       "uk",
	"tiếng việt":       "vi",
	"multi":            "all",
	"other":            "all",
	"all":              "all",
	"zh-hant":          "zh-Hant",
	"zh-hans":          "zh-Hans",
}

func normalizeLang(raw string) string {
	parts := strings.Split(raw, ",")
	seen := map[string]struct{}{}
	var normalized string
	for _, part := range parts {
		key := stripDirectionalMarks(strings.ToLower(strings.TrimSpace(part)))
		if key == "" {
			continue
		}
		if mapped, ok := langNormalizationMap[key]; ok {
			key = mapped
		}
		seen[key] = struct{}{}
		normalized = key
	}
	if len(seen) == 1 {
		return normalized
	}
	return "all"
}

func stripDirectionalMarks(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '‎', '‏', '؜':
			return -1
		default:
			return r
		}
	}, s)
}

func (idx *repoIndex) toParsedExtensions() []ParsedExtension {
	if idx.ExtensionList == nil {
		return nil
	}
	out := make([]ParsedExtension, 0, len(idx.ExtensionList.Extensions))
	for _, ext := range idx.ExtensionList.Extensions {
		langs := map[string]struct{}{}
		for _, s := range ext.Sources {
			langs[normalizeLang(s.Language)] = struct{}{}
		}
		lang := "all"
		if len(langs) == 1 {
			for l := range langs {
				lang = l
			}
		}
		out = append(out, ParsedExtension{
			Name:        ext.Name,
			PackageName: ext.PackageName,
			ApkURL:      ext.Resources.ApkURL,
			JarURL:      ext.Resources.JarURL,
			IconURL:     ext.Resources.IconURL,
			VersionName: ext.VersionName,
			Lang:        lang,

			IsNsfw:  ext.ContentWarning == contentNSFW,
			Sources: parsedSources(ext.Sources),
		})
	}
	return out
}

func parsedSources(in []source) []ParsedSource {
	out := make([]ParsedSource, 0, len(in))
	for _, s := range in {
		if s.ID != 0 {
			out = append(out, ParsedSource{ID: s.ID, Name: s.Name, Lang: normalizeLang(s.Language)})
		}
	}
	return out
}

func legacySources(in []legacySource) []ParsedSource {
	out := make([]ParsedSource, 0, len(in))
	for _, s := range in {
		if id, err := s.ID.Int64(); err == nil && id != 0 {
			out = append(out, ParsedSource{ID: id, Name: s.Name, Lang: normalizeLang(s.Lang)})
		}
	}
	return out
}

func legacyToParsedExtensions(exts []legacyRepoExtension, apkBaseURL string) []ParsedExtension {
	out := make([]ParsedExtension, 0, len(exts))
	for _, ext := range exts {
		out = append(out, ParsedExtension{
			Name:        ext.Name,
			PackageName: ext.Pkg,
			ApkURL:      apkBaseURL + ext.Apk,
			JarURL:      "",
			IconURL:     "",
			VersionName: ext.Version,
			Lang:        ext.Lang,
			Sources:     legacySources(ext.Sources),
		})
	}
	return out
}

func novelToParsedExtensions(exts []novelRepoEntry) []ParsedExtension {
	out := make([]ParsedExtension, 0, len(exts))
	for _, ext := range exts {
		out = append(out, ParsedExtension{
			Name:        ext.Name,
			PackageName: ext.ID,
			ApkURL:      "",
			JarURL:      ext.URL,
			IconURL:     ext.IconURL,
			VersionName: ext.Version,
			Lang:        ext.Lang,
			ContentType: contenttype.Novel,
		})
	}
	return out
}
