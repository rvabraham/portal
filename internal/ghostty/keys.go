package ghostty

import "go.mitchellh.com/libghostty"

// Key and Mods alias libghostty's keyboard types so callers outside this
// package do not import libghostty directly.
type Key = libghostty.Key
type Mods = libghostty.Mods

const (
	ModShift = libghostty.ModShift
	ModCtrl  = libghostty.ModCtrl
	ModAlt   = libghostty.ModAlt
	ModSuper = libghostty.ModSuper
)

// KeyEncoder encodes key events into terminal escape sequences using the
// terminal's current keyboard modes.
type KeyEncoder struct {
	enc *libghostty.KeyEncoder
}

// NewKeyEncoder allocates a new key encoder.
func NewKeyEncoder() (*KeyEncoder, error) {
	enc, err := libghostty.NewKeyEncoder()
	if err != nil {
		return nil, err
	}
	return &KeyEncoder{enc: enc}, nil
}

// Close releases the encoder.
func (k *KeyEncoder) Close() { k.enc.Close() }

// SetFromTerminal configures the encoder from a replica's active modes.
func (k *KeyEncoder) SetFromTerminal(t *libghostty.Terminal) error {
	if t == nil {
		return nil
	}
	return k.enc.SetFromTerminal(t)
}

// Encode serializes ev according to the encoder's mode flags.
func (k *KeyEncoder) Encode(ev *libghostty.KeyEvent) ([]byte, error) {
	return k.enc.Encode(ev)
}

// KeyEvent represents a single key press event.
type KeyEvent struct {
	ev *libghostty.KeyEvent
}

// NewKeyEvent allocates a new key event defaulted to press action.
func NewKeyEvent() (*KeyEvent, error) {
	ev, err := libghostty.NewKeyEvent()
	if err != nil {
		return nil, err
	}
	_ = ev.SetAction(libghostty.KeyActionPress)
	return &KeyEvent{ev: ev}, nil
}

// Close releases the event.
func (e *KeyEvent) Close() { e.ev.Close() }

// Raw returns the underlying libghostty event handle.
func (e *KeyEvent) Raw() *libghostty.KeyEvent { return e.ev }

// SetKey sets the physical key code.
func (e *KeyEvent) SetKey(key Key) error { return e.ev.SetKey(key) }

// SetMods sets the active modifier bitmask.
func (e *KeyEvent) SetMods(mods Mods) error { return e.ev.SetMods(mods) }

// SetUTF8 sets the text produced by the key event.
func (e *KeyEvent) SetUTF8(s string) error { return e.ev.SetUTF8(s) }

// SetUnshiftedCodepoint sets the unshifted Unicode scalar value.
func (e *KeyEvent) SetUnshiftedCodepoint(cp rune) error { return e.ev.SetUnshiftedCodepoint(cp) }

// Key code constants re-exported for key binding parsing.
const (
	KeyUnidentified  = libghostty.KeyUnidentified
	KeyA             = libghostty.KeyA
	KeyB             = libghostty.KeyB
	KeyC             = libghostty.KeyC
	KeyD             = libghostty.KeyD
	KeyE             = libghostty.KeyE
	KeyF             = libghostty.KeyF
	KeyG             = libghostty.KeyG
	KeyH             = libghostty.KeyH
	KeyI             = libghostty.KeyI
	KeyJ             = libghostty.KeyJ
	KeyK             = libghostty.KeyK
	KeyL             = libghostty.KeyL
	KeyM             = libghostty.KeyM
	KeyN             = libghostty.KeyN
	KeyO             = libghostty.KeyO
	KeyP             = libghostty.KeyP
	KeyQ             = libghostty.KeyQ
	KeyR             = libghostty.KeyR
	KeyS             = libghostty.KeyS
	KeyT             = libghostty.KeyT
	KeyU             = libghostty.KeyU
	KeyV             = libghostty.KeyV
	KeyW             = libghostty.KeyW
	KeyX             = libghostty.KeyX
	KeyY             = libghostty.KeyY
	KeyZ             = libghostty.KeyZ
	KeyDigit0        = libghostty.KeyDigit0
	KeyDigit1        = libghostty.KeyDigit1
	KeyDigit2        = libghostty.KeyDigit2
	KeyDigit3        = libghostty.KeyDigit3
	KeyDigit4        = libghostty.KeyDigit4
	KeyDigit5        = libghostty.KeyDigit5
	KeyDigit6        = libghostty.KeyDigit6
	KeyDigit7        = libghostty.KeyDigit7
	KeyDigit8        = libghostty.KeyDigit8
	KeyDigit9        = libghostty.KeyDigit9
	KeyEnter         = libghostty.KeyEnter
	KeyEscape        = libghostty.KeyEscape
	KeyTab           = libghostty.KeyTab
	KeyBackspace     = libghostty.KeyBackspace
	KeySpace         = libghostty.KeySpace
	KeyDelete        = libghostty.KeyDelete
	KeyInsert        = libghostty.KeyInsert
	KeyArrowUp       = libghostty.KeyArrowUp
	KeyArrowDown     = libghostty.KeyArrowDown
	KeyArrowLeft     = libghostty.KeyArrowLeft
	KeyArrowRight    = libghostty.KeyArrowRight
	KeyHome          = libghostty.KeyHome
	KeyEnd           = libghostty.KeyEnd
	KeyPageUp        = libghostty.KeyPageUp
	KeyPageDown      = libghostty.KeyPageDown
	KeyF1            = libghostty.KeyF1
	KeyF2            = libghostty.KeyF2
	KeyF3            = libghostty.KeyF3
	KeyF4            = libghostty.KeyF4
	KeyF5            = libghostty.KeyF5
	KeyF6            = libghostty.KeyF6
	KeyF7            = libghostty.KeyF7
	KeyF8            = libghostty.KeyF8
	KeyF9            = libghostty.KeyF9
	KeyF10           = libghostty.KeyF10
	KeyF11           = libghostty.KeyF11
	KeyF12           = libghostty.KeyF12
	KeyMinus         = libghostty.KeyMinus
	KeyEqual         = libghostty.KeyEqual
	KeyBracketLeft   = libghostty.KeyBracketLeft
	KeyBracketRight  = libghostty.KeyBracketRight
	KeyBackslash     = libghostty.KeyBackslash
	KeySemicolon     = libghostty.KeySemicolon
	KeyQuote         = libghostty.KeyQuote
	KeyBackquote     = libghostty.KeyBackquote
	KeyComma         = libghostty.KeyComma
	KeyPeriod        = libghostty.KeyPeriod
	KeySlash         = libghostty.KeySlash
)

// Raw returns the underlying libghostty terminal handle.
func (pt *Terminal) Raw() *libghostty.Terminal {
	if pt == nil {
		return nil
	}
	return pt.t
}

// Mode reports whether DEC private mode num is currently enabled.
func (pt *Terminal) Mode(num uint16) bool {
	if pt == nil || pt.t == nil {
		return false
	}
	on, err := pt.t.Mode(libghostty.NewMode(num, false))
	return err == nil && on
}
