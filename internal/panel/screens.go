package panel

// ScreenChoice is an entry in the "which cooler do you have?" picker. It
// decides the preview size and shape until a screen is plugged in; once one
// is connected, the size and shape it reports win.
type ScreenChoice struct {
	ID       string `json:"id"`
	Brand    string `json:"brand"`
	Label    string `json:"label"`
	Examples string `json:"examples"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Round    bool   `json:"round"`
}

// Brands in picker order.
var Brands = []string{"Thermalright", "NZXT", "Corsair"}

// ScreenChoices lists the screen sizes and shapes Phosphor supports, with
// the coolers known to use each.
var ScreenChoices = []ScreenChoice{
	{ID: "tr-480", Brand: "Thermalright", Label: "480 × 480 square", Examples: "Frozen Warframe 360 Ultra, other bulk-USB AIO screens", Width: 480, Height: 480},
	{ID: "tr-320", Brand: "Thermalright", Label: "320 × 320 square", Examples: "Frozen Horizon Pro, Frozen Magic Pro, Frozen Vision V2, Elite Vision, TARAN ARMS", Width: 320, Height: 320},
	{ID: "tr-360", Brand: "Thermalright", Label: "360 × 360 square", Examples: "Core Vision", Width: 360, Height: 360},
	{ID: "tr-240", Brand: "Thermalright", Label: "240 × 240 square", Examples: "small air-cooler screens", Width: 240, Height: 240},
	{ID: "tr-320x240", Brand: "Thermalright", Label: "320 × 240", Examples: "AS120 / BA120 Vision, Assassin Spirit 120 Vision, Frozen Warframe SE, Mjolnir Vision", Width: 320, Height: 240},
	{ID: "tr-640x480", Brand: "Thermalright", Label: "640 × 480", Examples: "", Width: 640, Height: 480},
	{ID: "tr-854x480", Brand: "Thermalright", Label: "854 × 480 wide", Examples: "", Width: 854, Height: 480},
	{ID: "tr-960x540", Brand: "Thermalright", Label: "960 × 540 wide", Examples: "", Width: 960, Height: 540},
	{ID: "tr-1280x480", Brand: "Thermalright", Label: "1280 × 480 bar", Examples: "Trofeo Vision", Width: 1280, Height: 480},
	{ID: "tr-1600x720", Brand: "Thermalright", Label: "1600 × 720 bar", Examples: "", Width: 1600, Height: 720},
	{ID: "tr-1920x462", Brand: "Thermalright", Label: "1920 × 462 bar", Examples: "Trofeo Vision 9.16", Width: 1920, Height: 462},

	{ID: "nzxt-640", Brand: "NZXT", Label: "640 × 640 round", Examples: "Kraken Elite 2023, Kraken Elite RGB 2024", Width: 640, Height: 640, Round: true},
	{ID: "nzxt-320", Brand: "NZXT", Label: "320 × 320 round", Examples: "Kraken Z53, Z63, Z73", Width: 320, Height: 320, Round: true},
	{ID: "nzxt-240", Brand: "NZXT", Label: "240 × 240 round", Examples: "Kraken 2023, Kraken Plus 2024", Width: 240, Height: 240, Round: true},

	{ID: "corsair-480", Brand: "Corsair", Label: "480 × 480 round", Examples: "iCUE H100i/H150i/H170i Elite LCD, LCD upgrade kit, iCUE LINK LCD, XC7 Elite LCD", Width: 480, Height: 480, Round: true},
}

// ScreenByID finds a picker entry.
func ScreenByID(id string) (ScreenChoice, bool) {
	for _, s := range ScreenChoices {
		if s.ID == id {
			return s, true
		}
	}
	return ScreenChoice{}, false
}

// DefaultScreen is the first choice for a brand.
func DefaultScreen(brand string) ScreenChoice {
	for _, s := range ScreenChoices {
		if s.Brand == brand {
			return s
		}
	}
	return ScreenChoices[0]
}

// Profile is a stand-in drawing profile for the preview.
func (s ScreenChoice) Profile() Profile {
	return Profile{Width: s.Width, Height: s.Height, Round: s.Round, Vendor: s.Brand, Model: s.Label,
		Format: FormatJPEG, JPEG: true, Known: true}
}
