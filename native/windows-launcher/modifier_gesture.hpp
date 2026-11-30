#pragma once
#include <cstdint>

namespace aide_desktop {
// Stateless about key identities: caller supplies only the selected key transition,
// other-held state and foreground window identity. No keystrokes are recorded.
class DoubleModifierGesture {
    std::uint64_t pressedAt = 0, lastTapAt = 0;
    std::uintptr_t previousWindow = 0;
    unsigned pressedKey = 0;
    bool hasTap = false;

public:
    void cancel() { *this = {}; }
    bool key(unsigned key, bool target, bool down, bool otherHeld,
             std::uintptr_t window, std::uint64_t time) {
        if (!target || !window || otherHeld) { cancel(); return false; }
        if (down) {
            if (pressedKey) { cancel(); return false; } // Repeated/held key.
            if (previousWindow != window) cancel();
            previousWindow = window;
            pressedAt = time;
            pressedKey = key;
            return false;
        }
        if (!pressedKey || key != pressedKey || previousWindow != window ||
            time < pressedAt || time - pressedAt > 400) { cancel(); return false; }
        pressedKey = 0;
        if (hasTap && time > lastTapAt && time - lastTapAt <= 800) {
            cancel();
            return true;
        }
        hasTap = true;
        lastTapAt = time;
        return false;
    }
};
}
