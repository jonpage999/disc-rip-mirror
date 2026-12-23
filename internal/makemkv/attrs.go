package makemkv

import "fmt"

// Attr is one attribute as MakeMKV said it, kept whether or not anything
// here uses it: the page shows them all (operator, 2026-12-23).
type Attr struct {
	ID    int    `json:"id"`
	Value string `json:"value"`
}

// attrNames are apdefs.h's AP_ItemAttributeId names, by number.
var attrNames = [...]string{"",
	"Type",
	"Name",
	"LangCode",
	"LangName",
	"CodecId",
	"CodecShort",
	"CodecLong",
	"ChapterCount",
	"Duration",
	"DiskSize",
	"DiskSizeBytes",
	"StreamTypeExtension",
	"Bitrate",
	"AudioChannelsCount",
	"AngleInfo",
	"SourceFileName",
	"AudioSampleRate",
	"AudioSampleSize",
	"VideoSize",
	"VideoAspectRatio",
	"VideoFrameRate",
	"StreamFlags",
	"DateTime",
	"OriginalTitleId",
	"SegmentsCount",
	"SegmentsMap",
	"OutputFileName",
	"MetadataLanguageCode",
	"MetadataLanguageName",
	"TreeInfo",
	"PanelTitle",
	"VolumeName",
	"OrderWeight",
	"OutputFormat",
	"OutputFormatDescription",
	"SeamlessInfo",
	"PanelText",
	"MkvFlags",
	"MkvFlagsText",
	"AudioChannelLayoutName",
	"OutputCodecShort",
	"OutputConversionType",
	"OutputAudioSampleRate",
	"OutputAudioSampleSize",
	"OutputAudioChannelsCount",
	"OutputAudioChannelLayoutName",
	"OutputAudioChannelLayout",
	"OutputAudioMixDescription",
	"Comment",
	"OffsetSequenceId",
}

// Name is the attribute's name in MakeMKV's own source, or its number.
func (a Attr) Name() string {
	if a.ID > 0 && a.ID < len(attrNames) {
		return attrNames[a.ID]
	}
	return fmt.Sprintf("attribute %d", a.ID)
}
