#pragma once

#include <cstdint>
#include <string>

// Worker intervals begin after a turn finishes, including failed turns.
class NativeWorkerSchedule {
    std::uint64_t next_ = 0;
    std::uint64_t refreshSince_ = 0;
    std::string refresh_;

public:
    bool due(std::uint64_t now) const { return now >= next_; }
    void finished(std::uint64_t now) { next_ = now + 2000; }

    // Give a pending helper refresh time to acquire the lifecycle lock. A
    // failed refresh must still leave the update worker able to make progress.
    bool deferUpdate(const std::string& request, std::uint64_t now) {
        if (request.empty()) {
            refresh_.clear();
            return false;
        }
        if (request != refresh_) {
            refresh_ = request;
            refreshSince_ = now;
        }
        return now - refreshSince_ < 30000;
    }
};
