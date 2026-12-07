package liveui

// Preset describes a one-click workflow configuration.
type Preset struct {
	ID          string
	Label       string
	Tag         string
	Description string
}

var Presets = []Preset{
	{ID: "best_mp4", Label: "Best MP4", Tag: "1080p H.264", Description: "Balanced 1080p MP4 with best audio"},
	{ID: "audio_podcast", Label: "Audio / MP3", Tag: "192k MP3", Description: "Extract audio with embedded cover & metadata"},
	{ID: "social_clip", Label: "Social Clip", Tag: "Trim + SB", Description: "Keyframe-accurate MP4 clip with SponsorBlock removal"},
	{ID: "animated_gif", Label: "Animated GIF", Tag: "15fps GIF", Description: "Palette-optimized 480px animated GIF"},
	{ID: "full_archive", Label: "Full Archive", Tag: "Best MKV", Description: "Best quality MKV with subs, chapters & metadata"},
	{ID: "transcript_only", Label: "Transcript", Tag: "Clean TXT", Description: "Subtitles & auto-captions cleaned to plain text"},
}

// ApplyPreset updates State fields according to the selected workflow preset.
func ApplyPreset(s *State, presetID string) {
	s.ActivePreset = presetID
	switch presetID {
	case "best_mp4":
		s.OutputKind = "video"
		s.VideoStream = "bestvideo[height<=1080]"
		s.AudioStream = "bestaudio"
		s.OutputFormat = "mp4"
		s.TranscriptOnly = false
		s.ForceKeyframesCuts = false
		s.SponsorBlockMode = "none"
		s.EmbedSubtitles = false
		s.WriteAutoSubs = false
		s.EmbedThumbnail = false
		s.EmbedChapters = false
		s.EmbedMetadata = false
	case "audio_podcast":
		s.OutputKind = "audio"
		s.VideoStream = "none"
		s.AudioStream = "bestaudio"
		s.OutputFormat = "mp3"
		s.AudioQuality = "192K"
		s.TranscriptOnly = false
		s.ForceKeyframesCuts = false
		s.SponsorBlockMode = "none"
		s.EmbedSubtitles = false
		s.WriteAutoSubs = false
		s.EmbedThumbnail = true
		s.EmbedChapters = false
		s.EmbedMetadata = true
	case "social_clip":
		s.OutputKind = "video"
		s.VideoStream = "bestvideo[height<=1080]"
		s.AudioStream = "bestaudio"
		s.OutputFormat = "mp4"
		s.TranscriptOnly = false
		s.ForceKeyframesCuts = true
		s.SponsorBlockMode = "remove"
		s.EmbedSubtitles = false
		s.WriteAutoSubs = false
		s.EmbedThumbnail = false
		s.EmbedChapters = false
		s.EmbedMetadata = false
	case "animated_gif":
		s.OutputKind = "video"
		s.VideoStream = "bestvideo[height<=720]"
		s.AudioStream = "none"
		s.OutputFormat = "gif"
		s.TranscriptOnly = false
		s.ForceKeyframesCuts = true
		s.SponsorBlockMode = "none"
		s.EmbedSubtitles = false
		s.WriteAutoSubs = false
		s.EmbedThumbnail = false
		s.EmbedChapters = false
		s.EmbedMetadata = false
	case "full_archive":
		s.OutputKind = "video"
		s.VideoStream = "bestvideo"
		s.AudioStream = "bestaudio"
		s.OutputFormat = "mkv"
		s.TranscriptOnly = false
		s.ForceKeyframesCuts = false
		s.SponsorBlockMode = "none"
		s.EmbedSubtitles = true
		s.WriteAutoSubs = true
		s.EmbedThumbnail = true
		s.EmbedChapters = true
		s.EmbedMetadata = true
	case "transcript_only":
		s.OutputKind = "transcript"
		s.OutputFormat = "txt"
		s.TranscriptOnly = true
		s.WriteAutoSubs = true
		s.SubFormat = "txt"
		s.SponsorBlockMode = "none"
	}
}
