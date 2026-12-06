#ifndef SIMULSYS_TESTLIB_H
#define SIMULSYS_TESTLIB_H

// Simulsys bundled Polygon/Codeforces-compatible testlib.h subset.
// Compiles cleanly under g++ -std=gnu++20 -O2 -Wall for standard SPJ checkers
// (registerTestlibCmd) and dual-process interactors (registerInteraction).

#include <algorithm>
#include <cctype>
#include <cerrno>
#include <climits>
#include <cmath>
#include <csignal>
#include <cstdarg>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <iostream>
#include <limits>
#include <sstream>
#include <string>
#include <vector>

enum TResult {
    _ok = 0,
    _wa = 1,
    _pe = 2,
    _fail = 3,
    _dirt = 4,
    _points = 7,
    _unexpected_eof = 8,
    _partially = 16
};

inline TResult _pc(int basePoints) {
    (void)basePoints;
    return _points;
}

enum TMode {
    _input = 0,
    _output = 1,
    _answer = 2
};

inline std::string testlib_vformat(const char* fmt, va_list ap) {
    if (!fmt) return "";
    va_list copy;
    va_copy(copy, ap);
    int n = std::vsnprintf(nullptr, 0, fmt, copy);
    va_end(copy);
    if (n <= 0) return "";
    std::string buf(static_cast<size_t>(n) + 1, '\0');
    std::vsnprintf(&buf[0], buf.size(), fmt, ap);
    buf.resize(static_cast<size_t>(n));
    return buf;
}

inline std::string testlib_format(const char* fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    std::string res = testlib_vformat(fmt, ap);
    va_end(ap);
    return res;
}

[[noreturn]] inline void quit(TResult result, const std::string& message = "") {
    const char* prefix = "";
    switch (result) {
        case _ok:
            prefix = "ok ";
            break;
        case _wa:
            prefix = "wrong answer ";
            break;
        case _pe:
        case _unexpected_eof:
            prefix = "wrong output format ";
            break;
        case _fail:
            prefix = "FAIL ";
            break;
        case _dirt:
            prefix = "wrong output format ";
            break;
        case _points:
            prefix = "";
            break;
        default:
            prefix = "";
            break;
    }
    if (result == _unexpected_eof) {
        result = _pe;
    }
    if (prefix[0] != '\0') {
        std::fprintf(stderr, "%s%s\n", prefix, message.c_str());
    } else {
        std::fprintf(stderr, "%s\n", message.c_str());
    }
    std::fflush(stderr);
    std::exit(static_cast<int>(result));
}

[[noreturn]] inline void quitf(TResult result, const char* fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    std::string msg = testlib_vformat(fmt, ap);
    va_end(ap);
    quit(result, msg);
}

[[noreturn]] inline void quitp(double points, const char* fmt = "", ...) {
    va_list ap;
    va_start(ap, fmt);
    std::string msg = testlib_vformat(fmt, ap);
    va_end(ap);
    if (msg.empty()) {
        std::fprintf(stderr, "points %.6f\n", points);
    } else {
        std::fprintf(stderr, "points %.6f %s\n", points, msg.c_str());
    }
    std::fflush(stderr);
    std::exit(static_cast<int>(_points));
}

inline void setName(const char* fmt, ...) {
    (void)fmt;
}

inline bool doubleCompare(double expected, double result, double maxDoubleError) {
    if (std::isnan(result) || std::isinf(result)) {
        return false;
    }
    if (std::fabs(expected - result) <= maxDoubleError + 1e-15) {
        return true;
    }
    double minv = std::min(expected * (1.0 - maxDoubleError), expected * (1.0 + maxDoubleError));
    double maxv = std::max(expected * (1.0 - maxDoubleError), expected * (1.0 + maxDoubleError));
    return result + 1e-15 >= minv && result <= maxv + 1e-15;
}

inline void ensure(bool cond) {
    if (!cond) {
        quit(_fail, "assertion failed");
    }
}

inline void ensuref(bool cond, const char* fmt, ...) {
    if (!cond) {
        va_list ap;
        va_start(ap, fmt);
        std::string msg = testlib_vformat(fmt, ap);
        va_end(ap);
        quit(_fail, msg);
    }
}

class InStream {
public:
    InStream() : file_(nullptr), owned_(false), mode_(_input) {}
    ~InStream() { close(); }

    void init(const std::string& path, TMode mode) {
        close();
        mode_ = mode;
        file_ = std::fopen(path.c_str(), "rb");
        owned_ = true;
        if (!file_) {
            if (mode_ == _output) {
                quit(_pe, "cannot open output file: " + path);
            }
            quit(_fail, "cannot open file: " + path);
        }
    }

    void init(FILE* f, TMode mode) {
        close();
        mode_ = mode;
        file_ = f;
        owned_ = false;
    }

    void close() {
        if (file_ && owned_) {
            std::fclose(file_);
        }
        file_ = nullptr;
        owned_ = false;
    }

    [[noreturn]] void quit(TResult result, const std::string& msg) const {
        if (mode_ != _output && (result == _wa || result == _pe || result == _unexpected_eof)) {
            ::quit(_fail, msg);
        }
        ::quit(result, msg);
    }

    [[noreturn]] void quitf(TResult result, const char* fmt, ...) const {
        va_list ap;
        va_start(ap, fmt);
        std::string msg = testlib_vformat(fmt, ap);
        va_end(ap);
        this->quit(result, msg);
    }

    int curChar() const {
        if (!file_) return EOF;
        int c = std::fgetc(file_);
        if (c != EOF) {
            std::ungetc(c, file_);
        }
        return c;
    }

    int nextChar() {
        if (!file_) return EOF;
        return std::fgetc(file_);
    }

    bool eof() const {
        return curChar() == EOF;
    }

    void skipBlanks() {
        while (true) {
            int c = curChar();
            if (c == EOF || !std::isspace(static_cast<unsigned char>(c))) {
                break;
            }
            nextChar();
        }
    }

    bool seekEof() {
        skipBlanks();
        return eof();
    }

    void readEof() {
        skipBlanks();
        if (!eof()) {
            quit(_pe, "expected EOF, found extra tokens");
        }
    }

    char readChar() {
        int c = nextChar();
        if (c == EOF) {
            quit(_unexpected_eof, "unexpected EOF while reading char");
        }
        return static_cast<char>(c);
    }

    void readSpace() {
        int c = nextChar();
        if (c != ' ') {
            quit(_pe, "expected space");
        }
    }

    void readEoln() {
        int c = nextChar();
        if (c == '\r') {
            if (curChar() == '\n') {
                nextChar();
            }
            return;
        }
        if (c != '\n') {
            quit(_pe, "expected EOLN");
        }
    }

    std::string readToken(const std::string& variableName = "") {
        skipBlanks();
        if (eof()) {
            quit(_unexpected_eof, variableName.empty() ? "unexpected EOF while reading token"
                                                       : "unexpected EOF while reading " + variableName);
        }
        std::string out;
        while (true) {
            int c = curChar();
            if (c == EOF || std::isspace(static_cast<unsigned char>(c))) {
                break;
            }
            out.push_back(static_cast<char>(nextChar()));
        }
        return out;
    }

    std::string readWord(const std::string& variableName = "") {
        return readToken(variableName);
    }

    std::string readLine(const std::string& variableName = "") {
        if (eof()) {
            quit(_unexpected_eof, variableName.empty() ? "unexpected EOF while reading line"
                                                       : "unexpected EOF while reading " + variableName);
        }
        std::string out;
        while (true) {
            int c = nextChar();
            if (c == EOF || c == '\n') {
                break;
            }
            if (c == '\r') {
                if (curChar() == '\n') {
                    nextChar();
                }
                break;
            }
            out.push_back(static_cast<char>(c));
        }
        return out;
    }

    std::string readString(const std::string& variableName = "") {
        return readLine(variableName);
    }

    long long readLong() {
        std::string tok = readToken("integer");
        char* end = nullptr;
        errno = 0;
        long long val = std::strtoll(tok.c_str(), &end, 10);
        if (errno != 0 || end == tok.c_str() || *end != '\0') {
            quit(_pe, "expected 64-bit integer, found '" + tok + "'");
        }
        return val;
    }

    long long readLong(long long minv, long long maxv, const std::string& variableName = "") {
        long long val = readLong();
        if (val < minv || val > maxv) {
            quit(_wa, testlib_format("%s out of range [%lld, %lld]: got %lld",
                                     variableName.empty() ? "value" : variableName.c_str(),
                                     minv, maxv, val));
        }
        return val;
    }

    int readInt() {
        long long val = readLong();
        if (val < std::numeric_limits<int>::min() || val > std::numeric_limits<int>::max()) {
            quit(_pe, testlib_format("value %lld does not fit in 32-bit int", val));
        }
        return static_cast<int>(val);
    }

    int readInt(int minv, int maxv, const std::string& variableName = "") {
        int val = readInt();
        if (val < minv || val > maxv) {
            quit(_wa, testlib_format("%s out of range [%d, %d]: got %d",
                                     variableName.empty() ? "value" : variableName.c_str(),
                                     minv, maxv, val));
        }
        return val;
    }

    double readDouble() {
        std::string tok = readToken("double");
        char* end = nullptr;
        errno = 0;
        double val = std::strtod(tok.c_str(), &end);
        if (errno != 0 || end == tok.c_str() || *end != '\0' || std::isnan(val) || std::isinf(val)) {
            quit(_pe, "expected finite double, found '" + tok + "'");
        }
        return val;
    }

    double readDouble(double minv, double maxv, const std::string& variableName = "") {
        double val = readDouble();
        if (val < minv || val > maxv) {
            quit(_wa, testlib_format("%s out of range [%.6f, %.6f]: got %.6f",
                                     variableName.empty() ? "value" : variableName.c_str(),
                                     minv, maxv, val));
        }
        return val;
    }

    std::vector<int> readInts(int n, int minv = std::numeric_limits<int>::min(),
                              int maxv = std::numeric_limits<int>::max(),
                              const std::string& variableName = "") {
        std::vector<int> res;
        res.reserve(static_cast<size_t>(std::max(0, n)));
        for (int i = 0; i < n; ++i) {
            res.push_back(readInt(minv, maxv, variableName));
        }
        return res;
    }

    std::vector<long long> readLongs(int n, long long minv = std::numeric_limits<long long>::min(),
                                     long long maxv = std::numeric_limits<long long>::max(),
                                     const std::string& variableName = "") {
        std::vector<long long> res;
        res.reserve(static_cast<size_t>(std::max(0, n)));
        for (int i = 0; i < n; ++i) {
            res.push_back(readLong(minv, maxv, variableName));
        }
        return res;
    }

private:
    FILE* file_;
    bool owned_;
    TMode mode_;
};

inline InStream inf;
inline InStream ouf;
inline InStream ans;
inline std::ofstream tout;

inline void registerTestlibCmd(int argc, char* argv[]) {
    if (argc < 4) {
        quit(_fail, "registerTestlibCmd requires 3 arguments: <input> <output> <answer>");
    }
    inf.init(argv[1], _input);
    ouf.init(argv[2], _output);
    ans.init(argv[3], _answer);
}

inline void registerInteraction(int argc, char* argv[]) {
#ifdef SIGPIPE
    std::signal(SIGPIPE, SIG_IGN);
#endif
    if (argc < 3) {
        quit(_fail, "registerInteraction requires at least 2 arguments: <input> <tout> [answer]");
    }
    inf.init(argv[1], _input);
    ouf.init(stdin, _output);
    tout.open(argv[2], std::ios::out | std::ios::binary);
    if (argc >= 4) {
        ans.init(argv[3], _answer);
    }
}

#endif // SIMULSYS_TESTLIB_H
