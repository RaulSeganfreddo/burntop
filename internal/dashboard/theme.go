package dashboard

// The colour themes. Their colours are those of well known themes, with the
// faint text lightened where it was too dark to read.

import (
	"math"
	"slices"
	"strconv"
)

// role is what a colour stands for.
type role int

const (
	textRole role = iota
	faintRole
	trackRole // the empty part of a bar
	listRole
	limitRole
	warnRole // only for what is close to a limit, as is badRole
	badRole
	spendRole // the first of the colours of the providers in the chart
	spend2Role
	spend3Role
	roles
)

type rgb [3]uint8

// theme is a set of colours, either of its own or among the sixteen of the
// terminal.
type theme struct {
	name string
	// code is the SGR code of each role, for the theme of the terminal.
	code   *[roles]string
	back   rgb
	colors [roles]rgb
}

// The background and then the roles, in their order.
var themes = []theme{
	newTheme("ayu", "0b0e14 bfbdb6 565b66 2a2e38 dfbfff 95e6cb e6b450 f07178 59c2ff d2a6ff b8cc52"),
	newTheme("catppuccin", "1e1e2e cdd6f4 7f849c 45475a cba6f7 94e2d5 f9e2af f38ba8 89b4fa f5c2e7 94e2d5"),
	newTheme("dracula", "282a36 f8f8f2 6272a4 44475a bd93f9 8be9fd f1fa8c ff5555 ff79c6 bd93f9 50fa7b"),
	newTheme("gruvbox", "282828 ebdbb2 928374 504945 a89984 8ec07c fabd2f fb4934 83a598 d3869b b8bb26"),
	newTheme("monokai", "272822 f8f8f2 75715e 49483e a6e22e 66d9ef e6db74 f92672 ae81ff fd971f a6e22e"),
	newTheme("nord", "2e3440 d8dee9 4c566a 434c5e 81a1c1 88c0d0 ebcb8b bf616a b48ead a3be8c 8fbcbb"),
	newTheme("tokyo-night", "1a1b26 c0caf5 565f89 3b4261 7aa2f7 7dcfff e0af68 f7768e bb9af7 9ece6a 1abc9c"),
	{name: "terminal", code: &[roles]string{"", "2", "2", "36", "32", "33", "31", "36", "35", "34"}},
}

// terminalTheme is the one that follows the colours of the terminal.
var terminalTheme = &themes[len(themes)-1]

// themeIndex returns where the theme of that name is, or else the first.
func themeIndex(name string) int {
	return max(slices.IndexFunc(themes, func(t theme) bool { return t.name == name }), 0)
}

// The least contrast of the faint text with the background.
const faintContrast = 4.2

func newTheme(name, hex string) theme {
	t := theme{name: name}
	color := func(i int) rgb {
		n, err := strconv.ParseUint(hex[7*i:7*i+6], 16, 32)
		if err != nil {
			panic(err)
		}
		return rgb{uint8(n >> 16), uint8(n >> 8), uint8(n)}
	}
	t.back = color(0)
	for r := range roles {
		t.colors[r] = color(int(r) + 1)
	}
	// The comments of many themes are too dark for small text.
	faint := t.colors[faintRole]
	for step := 1; step <= 20 && contrast(t.colors[faintRole], t.back) < faintContrast; step++ {
		t.colors[faintRole] = mix(t.colors[textRole], faint, float64(step)/20)
	}
	return t
}

// indexed returns the closest of the 256 colours of a terminal, among the cube
// and the grays: the first sixteen are not the same everywhere. The conversion
// of Bubble Tea turns some dark grays into blue.
func indexed(c rgb) int {
	steps := [6]int{0, 95, 135, 175, 215, 255}
	// The closest step of the cube, for each part.
	cube, gray := 16, 0
	distance := 0
	for i, weight := range [3]int{36, 6, 1} {
		closest := 0
		for n, v := range steps {
			if abs(v-int(c[i])) < abs(steps[closest]-int(c[i])) {
				closest = n
			}
		}
		cube += weight * closest
		distance += (steps[closest] - int(c[i])) * (steps[closest] - int(c[i]))
		gray += int(c[i])
	}
	// The grays go from 8 to 238, in steps of ten.
	n := min(max((gray/3-8+5)/10, 0), 23)
	v := 8 + 10*n
	if d := (v-int(c[0]))*(v-int(c[0])) + (v-int(c[1]))*(v-int(c[1])) + (v-int(c[2]))*(v-int(c[2])); d < distance {
		return 232 + n
	}
	return cube
}

func abs(n int) int { return max(n, -n) }

// mix returns a colour that is a by part, and b for the rest.
func mix(a, b rgb, part float64) rgb {
	var out rgb
	for i := range out {
		out[i] = uint8(math.Round(float64(a[i])*part + float64(b[i])*(1-part)))
	}
	return out
}

// contrast is that of WCAG, from 1 to 21.
func contrast(a, b rgb) float64 {
	light := func(c rgb) float64 {
		var linear [3]float64
		for i, v := range c {
			x := float64(v) / 255
			if x <= 0.04045 {
				linear[i] = x / 12.92
			} else {
				linear[i] = math.Pow((x+0.055)/1.055, 2.4)
			}
		}
		return 0.2126*linear[0] + 0.7152*linear[1] + 0.0722*linear[2]
	}
	high, low := light(a), light(b)
	if high < low {
		high, low = low, high
	}
	return (high + 0.05) / (low + 0.05)
}
