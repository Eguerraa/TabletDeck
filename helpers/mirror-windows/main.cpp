// tabletdeck-mirror.exe: the Windows side of screen mirroring and the external screen.
//
// Same command line and stdout protocol as the macOS helper (helpers/mirror/main.swift), so the
// agent (Go, internal/mirror) runs either one the same way:
//
//   tabletdeck-mirror list
//       Prints the displays that can be mirrored, as JSON.
//   tabletdeck-mirror stream (--display ID | --virtual WxH) [--max WxH] [--scale 0.4-1] [--fps N] [--bitrate BPS]
//       Captures a display with DXGI Desktop Duplication, converts it to NV12 on the GPU, encodes
//       H.264 with the GPU's Media Foundation encoder (low-latency mode) and writes packets to stdout:
//       type (1 byte) | timestamp in µs (8, big endian) | length (4, big endian) | payload.
//       Types: 1 = H.264 access unit (Annex B), 3 = JSON info, 4 = pointer position, 5 = pointer image.
//       Reads JSON lines on stdin: {"t":"key"} asks for a key frame, {"t":"loss","f":…} reports loss,
//       {"t":"scale","f":…} changes the picture size; click/down/move/up/wheel/text/keycode are posted
//       as mouse and keyboard input on that display. EOF on stdin stops the stream.
//
// The pointer is never drawn into the video (Desktop Duplication leaves it out); its position and
// shape go separately so the tablet draws it without the video's delay.
//
// Build: build.cmd (Visual Studio Build Tools, x64).

#define _CRT_SECURE_NO_WARNINGS
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <d3d11.h>
#include <d3d11_1.h>
#include <dxgi1_2.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <mferror.h>
#include <codecapi.h>
#include <strmif.h>
#include <wincodec.h>
#include <wrl/client.h>
#include <io.h>
#include <fcntl.h>

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <condition_variable>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <map>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#pragma comment(lib, "d3d11.lib")
#pragma comment(lib, "dxgi.lib")
#pragma comment(lib, "mfplat.lib")
#pragma comment(lib, "mfuuid.lib")
#pragma comment(lib, "mf.lib")
#pragma comment(lib, "strmiids.lib")
#pragma comment(lib, "windowscodecs.lib")
#pragma comment(lib, "ole32.lib")
#pragma comment(lib, "oleaut32.lib")
#pragma comment(lib, "user32.lib")
#pragma comment(lib, "gdi32.lib")

using Microsoft::WRL::ComPtr;

// ---------------------------------------------------------------- output

static std::mutex g_out;

static uint64_t nowMicros() {
    static LARGE_INTEGER freq = [] { LARGE_INTEGER f; QueryPerformanceFrequency(&f); return f; }();
    LARGE_INTEGER c;
    QueryPerformanceCounter(&c);
    return (uint64_t)((double)c.QuadPart * 1e6 / (double)freq.QuadPart);
}

static void emit(uint8_t type, uint64_t ts, const void* data, uint32_t len) {
    uint8_t hdr[13];
    hdr[0] = type;
    for (int i = 0; i < 8; i++) hdr[1 + i] = (uint8_t)(ts >> (56 - 8 * i));
    for (int i = 0; i < 4; i++) hdr[9 + i] = (uint8_t)(len >> (24 - 8 * i));
    std::lock_guard<std::mutex> lk(g_out);
    fwrite(hdr, 1, 13, stdout);
    if (len) fwrite(data, 1, len, stdout);
    fflush(stdout);
}

static void emitJSON(uint8_t type, const std::string& s) { emit(type, nowMicros(), s.data(), (uint32_t)s.size()); }

static std::string jsonEscape(const std::string& s) {
    std::string o;
    for (char c : s) {
        if (c == '"' || c == '\\') { o += '\\'; o += c; }
        else if ((unsigned char)c < 0x20) { char b[8]; snprintf(b, sizeof b, "\\u%04x", c); o += b; }
        else o += c;
    }
    return o;
}

static void info(const std::string& json) { emitJSON(3, json); }

[[noreturn]] static void fail(const std::string& msg) {
    info("{\"error\":\"" + jsonEscape(msg) + "\"}");
    exit(1);
}

static std::string hr(HRESULT h) { char b[32]; snprintf(b, sizeof b, "0x%08lx", (unsigned long)h); return b; }

// ---------------------------------------------------------------- tiny JSON reader for input lines

// Input lines are flat objects of strings and numbers: {"t":"move","x":0.5,"y":0.25}.
struct Msg {
    std::map<std::string, std::string> s;
    std::map<std::string, double> n;
    bool has(const char* k) const { return n.count(k) > 0; }
    double num(const char* k, double d = 0) const { auto i = n.find(k); return i == n.end() ? d : i->second; }
    std::string str(const char* k) const { auto i = s.find(k); return i == s.end() ? "" : i->second; }
};

static bool parseMsg(const std::string& line, Msg& m) {
    size_t i = 0, n = line.size();
    auto ws = [&] { while (i < n && isspace((unsigned char)line[i])) i++; };
    auto str = [&](std::string& out) -> bool {
        if (i >= n || line[i] != '"') return false;
        i++;
        while (i < n && line[i] != '"') {
            char c = line[i++];
            if (c == '\\' && i < n) {
                char e = line[i++];
                switch (e) {
                case 'n': out += '\n'; break;
                case 't': out += '\t'; break;
                case 'r': out += '\r'; break;
                case 'u': {
                    if (i + 4 > n) return false;
                    unsigned cp = (unsigned)strtoul(line.substr(i, 4).c_str(), nullptr, 16);
                    i += 4;
                    if (cp >= 0xD800 && cp <= 0xDBFF && i + 6 <= n && line[i] == '\\' && line[i + 1] == 'u') {
                        unsigned lo = (unsigned)strtoul(line.substr(i + 2, 4).c_str(), nullptr, 16);
                        i += 6;
                        cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                    }
                    // to UTF-8
                    if (cp < 0x80) out += (char)cp;
                    else if (cp < 0x800) { out += (char)(0xC0 | (cp >> 6)); out += (char)(0x80 | (cp & 0x3F)); }
                    else if (cp < 0x10000) { out += (char)(0xE0 | (cp >> 12)); out += (char)(0x80 | ((cp >> 6) & 0x3F)); out += (char)(0x80 | (cp & 0x3F)); }
                    else { out += (char)(0xF0 | (cp >> 18)); out += (char)(0x80 | ((cp >> 12) & 0x3F)); out += (char)(0x80 | ((cp >> 6) & 0x3F)); out += (char)(0x80 | (cp & 0x3F)); }
                    break;
                }
                default: out += e;
                }
            } else out += c;
        }
        if (i >= n) return false;
        i++;
        return true;
    };
    ws();
    if (i >= n || line[i] != '{') return false;
    i++;
    while (true) {
        ws();
        if (i < n && line[i] == '}') return true;
        std::string key;
        if (!str(key)) return false;
        ws();
        if (i >= n || line[i] != ':') return false;
        i++;
        ws();
        if (i < n && line[i] == '"') {
            std::string v;
            if (!str(v)) return false;
            m.s[key] = v;
        } else {
            size_t st = i;
            while (i < n && line[i] != ',' && line[i] != '}') i++;
            std::string v = line.substr(st, i - st);
            if (v == "true") m.n[key] = 1;
            else if (v == "false" || v == "null") m.n[key] = 0;
            else m.n[key] = atof(v.c_str());
        }
        ws();
        if (i < n && line[i] == ',') { i++; continue; }
        if (i < n && line[i] == '}') return true;
        return false;
    }
}

// ---------------------------------------------------------------- displays

struct Display {
    int id;                    // stable within a run: adapter * 16 + output + 1
    ComPtr<IDXGIAdapter1> adapter;
    ComPtr<IDXGIOutput1> output;
    RECT rect;                 // desktop coordinates, pixels
    bool main;
    std::wstring name;         // \\.\DISPLAYn
};

static std::vector<Display> displays() {
    std::vector<Display> out;
    ComPtr<IDXGIFactory1> f;
    if (FAILED(CreateDXGIFactory1(IID_PPV_ARGS(&f)))) return out;
    ComPtr<IDXGIAdapter1> a;
    for (UINT ai = 0; SUCCEEDED(f->EnumAdapters1(ai, &a)) && a; ai++) {
        ComPtr<IDXGIOutput> o;
        // Stop at the first failure, not only at "not found": without a signed-in desktop (a
        // service or SSH session) Windows returns other errors and no output.
        for (UINT oi = 0; SUCCEEDED(a->EnumOutputs(oi, &o)) && o; oi++) {
            DXGI_OUTPUT_DESC d;
            o->GetDesc(&d);
            ComPtr<IDXGIOutput1> o1;
            if (d.AttachedToDesktop && SUCCEEDED(o.As(&o1))) {
                Display x;
                x.id = (int)(ai * 16 + oi + 1);
                x.adapter = a;
                x.output = o1;
                x.rect = d.DesktopCoordinates;
                x.main = d.DesktopCoordinates.left == 0 && d.DesktopCoordinates.top == 0;
                x.name = d.DeviceName;
                out.push_back(x);
            }
            o.Reset();
        }
        a.Reset();
    }
    return out;
}

static void listMode() {
    std::string s = "{\"windows\":[],\"displays\":[";
    bool first = true;
    for (auto& d : displays()) {
        char b[160];
        snprintf(b, sizeof b, "%s{\"id\":%d,\"w\":%ld,\"h\":%ld,\"main\":%s}", first ? "" : ",", d.id,
                 d.rect.right - d.rect.left, d.rect.bottom - d.rect.top, d.main ? "true" : "false");
        s += b;
        first = false;
    }
    s += "]}";
    fwrite(s.data(), 1, s.size(), stdout);
    fflush(stdout);
}

// ---------------------------------------------------------------- sizes

static double g_scale = 1.0;  // the "lighter stream" option

static std::pair<int, int> fitSize(double w, double h, double maxW, double maxH) {
    double lng = std::max(maxW, maxH), sht = std::min(maxW, maxH);
    double s = std::min({1.0, lng / std::max(w, h), sht / std::min(w, h)});
    auto even = [&](double v) { return std::max(2, ((int)(v * s)) & ~1); };
    return {even(w), even(h)};
}

static std::pair<int, int> scaled(std::pair<int, int> p) {
    if (g_scale >= 1) return p;
    return {std::max(2, ((int)(p.first * g_scale)) & ~1), std::max(2, ((int)(p.second * g_scale)) & ~1)};
}

// ---------------------------------------------------------------- encoder

// H.264 with the GPU's Media Foundation encoder (NVENC, Quick Sync or AMF behind it). Hardware
// encoders are asynchronous: they ask for input and announce output through events.
class Encoder {
public:
    ComPtr<IMFTransform> mft;
    ComPtr<IMFMediaEventGenerator> events;
    ComPtr<ICodecAPI> codec;
    ComPtr<IMFDXGIDeviceManager> manager;
    UINT token = 0;
    DWORD inID = 0, outID = 0;
    int width = 0, height = 0, fps = 60;
    std::atomic<int> needInput{0};
    std::atomic<bool> running{false};
    std::thread loop;
    std::mutex mu;  // ProcessInput / ProcessOutput / settings

    bool open(ID3D11Device* dev, LUID luid, int ow, int oh, int fpsIn, int bitrate, std::string& err) {
        width = ow; height = oh; fps = fpsIn;
        MFT_REGISTER_TYPE_INFO outInfo = {MFMediaType_Video, MFVideoFormat_H264};
        ComPtr<IMFAttributes> enumAttrs;
        MFCreateAttributes(&enumAttrs, 1);
        enumAttrs->SetBlob(MFT_ENUM_ADAPTER_LUID, (const UINT8*)&luid, sizeof(luid));
        IMFActivate** acts = nullptr;
        UINT32 n = 0;
        HRESULT h1 = MFTEnum2(MFT_CATEGORY_VIDEO_ENCODER, MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER,
                              nullptr, &outInfo, enumAttrs.Get(), &acts, &n);
        if (FAILED(h1) || n == 0) {
            if (acts) CoTaskMemFree(acts);
            err = "no hardware H.264 encoder on this GPU (" + hr(h1) + ")";
            return false;
        }
        HRESULT h = acts[0]->ActivateObject(IID_PPV_ARGS(&mft));
        for (UINT32 i = 0; i < n; i++) acts[i]->Release();
        CoTaskMemFree(acts);
        if (FAILED(h)) { err = "can't start the H.264 encoder (" + hr(h) + ")"; return false; }

        ComPtr<IMFAttributes> attrs;
        mft->GetAttributes(&attrs);
        attrs->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, TRUE);
        attrs->SetUINT32(MF_LOW_LATENCY, TRUE);

        if (FAILED(h = MFCreateDXGIDeviceManager(&token, &manager)) || FAILED(h = manager->ResetDevice(dev, token)) ||
            FAILED(h = mft->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, (ULONG_PTR)manager.Get()))) {
            err = "the encoder can't use the GPU (" + hr(h) + ")";
            return false;
        }
        if (mft->GetStreamIDs(1, &inID, 1, &outID) == E_NOTIMPL) { inID = 0; outID = 0; }

        if (SUCCEEDED(mft.As(&codec))) {
            VARIANT v;
            VariantInit(&v);
            v.vt = VT_UI4; v.ulVal = eAVEncCommonRateControlMode_CBR; codec->SetValue(&CODECAPI_AVEncCommonRateControlMode, &v);
            v.vt = VT_UI4; v.ulVal = (ULONG)bitrate; codec->SetValue(&CODECAPI_AVEncCommonMeanBitRate, &v);
            v.vt = VT_BOOL; v.boolVal = VARIANT_TRUE; codec->SetValue(&CODECAPI_AVLowLatencyMode, &v);
            v.vt = VT_UI4; v.ulVal = (ULONG)(fps * 10); codec->SetValue(&CODECAPI_AVEncMPVGOPSize, &v);
            v.vt = VT_UI4; v.ulVal = 0; codec->SetValue(&CODECAPI_AVEncMPVDefaultBPictureCount, &v);
            // speed over quality, as on the Mac: the fastest preset the encoder has (ignored where unsupported)
            v.vt = VT_UI4; v.ulVal = 0; codec->SetValue(&CODECAPI_AVEncCommonQualityVsSpeed, &v);
        }

        ComPtr<IMFMediaType> ot;
        MFCreateMediaType(&ot);
        ot->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
        ot->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_H264);
        ot->SetUINT32(MF_MT_AVG_BITRATE, (UINT32)bitrate);
        MFSetAttributeSize(ot.Get(), MF_MT_FRAME_SIZE, ow, oh);
        MFSetAttributeRatio(ot.Get(), MF_MT_FRAME_RATE, fps, 1);
        MFSetAttributeRatio(ot.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
        ot->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
        ot->SetUINT32(MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_Base);
        if (FAILED(h = mft->SetOutputType(outID, ot.Get(), 0))) { err = "the encoder refused the H.264 settings (" + hr(h) + ")"; return false; }

        ComPtr<IMFMediaType> it;
        MFCreateMediaType(&it);
        it->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
        it->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12);
        MFSetAttributeSize(it.Get(), MF_MT_FRAME_SIZE, ow, oh);
        MFSetAttributeRatio(it.Get(), MF_MT_FRAME_RATE, fps, 1);
        MFSetAttributeRatio(it.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
        it->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
        if (FAILED(h = mft->SetInputType(inID, it.Get(), 0))) { err = "the encoder refused NV12 input (" + hr(h) + ")"; return false; }

        if (FAILED(h = mft.As(&events))) { err = "the encoder isn't asynchronous (" + hr(h) + ")"; return false; }
        mft->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
        running = true;
        loop = std::thread([this] { eventLoop(); });
        return true;
    }

    void eventLoop() {
        while (running) {
            ComPtr<IMFMediaEvent> ev;
            if (FAILED(events->GetEvent(0, &ev))) break;
            MediaEventType t;
            ev->GetType(&t);
            if (t == METransformNeedInput) needInput++;
            else if (t == METransformHaveOutput) drain();
        }
    }

    void drain() {
        std::lock_guard<std::mutex> lk(mu);
        MFT_OUTPUT_DATA_BUFFER out = {};
        out.dwStreamID = outID;
        DWORD status = 0;
        HRESULT h = mft->ProcessOutput(0, 1, &out, &status);
        if (out.pEvents) out.pEvents->Release();
        if (FAILED(h) || !out.pSample) return;
        ComPtr<IMFSample> s;
        s.Attach(out.pSample);
        LONGLONG t = 0;
        s->GetSampleTime(&t);
        ComPtr<IMFMediaBuffer> buf;
        if (FAILED(s->ConvertToContiguousBuffer(&buf))) return;
        BYTE* p = nullptr;
        DWORD len = 0;
        if (SUCCEEDED(buf->Lock(&p, nullptr, &len))) {
            emit(1, (uint64_t)(t / 10), p, len);  // sample time is in 100 ns
            buf->Unlock();
        }
    }

    // Encodes one NV12 texture. Returns false when the encoder isn't ready for more yet.
    bool encode(ID3D11Texture2D* tex, uint64_t micros, bool key) {
        if (needInput <= 0) return false;
        ComPtr<IMFMediaBuffer> buf;
        if (FAILED(MFCreateDXGISurfaceBuffer(__uuidof(ID3D11Texture2D), tex, 0, FALSE, &buf))) return false;
        ComPtr<IMFSample> s;
        MFCreateSample(&s);
        s->AddBuffer(buf.Get());
        s->SetSampleTime((LONGLONG)micros * 10);
        s->SetSampleDuration(10'000'000 / fps);
        std::lock_guard<std::mutex> lk(mu);
        if (key && codec) {
            VARIANT v; VariantInit(&v); v.vt = VT_UI4; v.ulVal = 1;
            codec->SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &v);
        }
        if (FAILED(mft->ProcessInput(inID, s.Get(), 0))) return false;
        needInput--;
        return true;
    }

    void setBitrate(int bps) {
        std::lock_guard<std::mutex> lk(mu);
        if (!codec) return;
        VARIANT v; VariantInit(&v); v.vt = VT_UI4; v.ulVal = (ULONG)bps;
        codec->SetValue(&CODECAPI_AVEncCommonMeanBitRate, &v);
    }

    void close() {
        if (!mft) return;
        running = false;
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
        mft->ProcessMessage(MFT_MESSAGE_COMMAND_DRAIN, 0);
        if (auto sh = ComPtr<IMFShutdown>(); SUCCEEDED(mft.As(&sh))) sh->Shutdown();
        if (loop.joinable()) loop.detach();
    }
};

// ---------------------------------------------------------------- capture

class Capture {
public:
    Display disp;
    ComPtr<ID3D11Device> dev;
    ComPtr<ID3D11DeviceContext> ctx;
    ComPtr<IDXGIOutputDuplication> dup;
    ComPtr<ID3D11VideoDevice> vdev;
    ComPtr<ID3D11VideoContext> vctx;
    ComPtr<ID3D11VideoProcessorEnumerator> venum;
    ComPtr<ID3D11VideoProcessor> vproc;
    ComPtr<ID3D11Texture2D> bgra;           // last captured frame, ours
    std::vector<ComPtr<ID3D11Texture2D>> nv12;  // a few output textures the encoder may still hold
    size_t nv12Next = 0;
    Encoder enc;
    int srcW = 0, srcH = 0, outW = 0, outH = 0, fps = 60;
    int fullBitrate = 0, bitrate = 0, curBitrate = 0, cleanReports = 0;
    double maxW = 1920, maxH = 1200;
    std::atomic<bool> keyWanted{true};
    std::atomic<double> wantScale{-1};
    std::atomic<double> loss{-1};
    bool haveFrame = false;

    void start(const Display& d, int fpsIn, int bitrateIn, double mw, double mh) {
        disp = d; fps = fpsIn; fullBitrate = bitrateIn; maxW = mw; maxH = mh;
        D3D_FEATURE_LEVEL fl[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
        HRESULT h = D3D11CreateDevice(d.adapter.Get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr,
                                      D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
                                      fl, 2, D3D11_SDK_VERSION, &dev, nullptr, &ctx);
        if (FAILED(h)) fail("can't open the graphics card (" + hr(h) + ")");
        ComPtr<ID3D10Multithread> mt;
        if (SUCCEEDED(ctx.As(&mt))) mt->SetMultithreadProtected(TRUE);  // the encoder uses the device too
        if (FAILED(dev.As(&vdev)) || FAILED(ctx.As(&vctx))) fail("the graphics card has no video processor");
        duplicate();
        srcW = d.rect.right - d.rect.left;
        srcH = d.rect.bottom - d.rect.top;
        build();
        char b[160];
        snprintf(b, sizeof b, "{\"size\":[%d,%d],\"points\":[%d,%d]}", outW, outH, srcW, srcH);
        info(b);
    }

    void duplicate() {
        dup.Reset();
        HRESULT h = disp.output->DuplicateOutput(dev.Get(), &dup);
        if (h == E_ACCESSDENIED) fail("Windows won't share this screen right now (a login or admin prompt is showing). Try again.");
        if (h == DXGI_ERROR_NOT_CURRENTLY_AVAILABLE) fail("Too many apps are capturing this screen already.");
        if (FAILED(h)) fail("can't capture this screen (" + hr(h) + "). Is someone signed in on the PC?");
    }

    // (Re)builds the converter and encoder for the current output size.
    void build() {
        auto sz = scaled(fitSize(srcW, srcH, maxW, maxH));
        outW = sz.first; outH = sz.second;
        bitrate = (int)(fullBitrate * g_scale * g_scale);
        curBitrate = bitrate;

        D3D11_VIDEO_PROCESSOR_CONTENT_DESC cd = {};
        cd.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
        cd.InputWidth = srcW; cd.InputHeight = srcH;
        cd.OutputWidth = outW; cd.OutputHeight = outH;
        cd.Usage = D3D11_VIDEO_USAGE_OPTIMAL_SPEED;
        venum.Reset(); vproc.Reset();
        if (FAILED(vdev->CreateVideoProcessorEnumerator(&cd, &venum)) || FAILED(vdev->CreateVideoProcessor(venum.Get(), 0, &vproc)))
            fail("the graphics card can't convert the picture");
        // Full-range RGB in, studio-range YUV out (what decoders expect).
        D3D11_VIDEO_PROCESSOR_COLOR_SPACE in = {}, out = {};
        in.RGB_Range = 0;
        out.RGB_Range = 1; out.YCbCr_Matrix = 1; out.Nominal_Range = D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235;
        vctx->VideoProcessorSetStreamColorSpace(vproc.Get(), 0, &in);
        vctx->VideoProcessorSetOutputColorSpace(vproc.Get(), &out);

        D3D11_TEXTURE2D_DESC td = {};
        td.Width = srcW; td.Height = srcH; td.MipLevels = 1; td.ArraySize = 1;
        td.Format = DXGI_FORMAT_B8G8R8A8_UNORM; td.SampleDesc.Count = 1;
        td.Usage = D3D11_USAGE_DEFAULT; td.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
        bgra.Reset();
        if (FAILED(dev->CreateTexture2D(&td, nullptr, &bgra))) fail("out of graphics memory");
        nv12.clear();
        for (int i = 0; i < 6; i++) {
            D3D11_TEXTURE2D_DESC nd = {};
            nd.Width = outW; nd.Height = outH; nd.MipLevels = 1; nd.ArraySize = 1;
            nd.Format = DXGI_FORMAT_NV12; nd.SampleDesc.Count = 1;
            nd.Usage = D3D11_USAGE_DEFAULT; nd.BindFlags = D3D11_BIND_RENDER_TARGET;
            ComPtr<ID3D11Texture2D> t;
            if (FAILED(dev->CreateTexture2D(&nd, nullptr, &t))) fail("out of graphics memory");
            nv12.push_back(t);
        }
        enc.close();
        enc.~Encoder();
        new (&enc) Encoder();
        DXGI_ADAPTER_DESC1 ad;
        disp.adapter->GetDesc1(&ad);
        std::string err;
        if (!enc.open(dev.Get(), ad.AdapterLuid, outW, outH, fps, curBitrate, err)) fail(err);
        haveFrame = false;
        keyWanted = true;
    }

    // Converts the last captured frame and hands it to the encoder.
    void encodeLast() {
        if (!haveFrame) return;
        ComPtr<ID3D11Texture2D> dst = nv12[nv12Next];
        D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC iv = {};
        iv.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
        ComPtr<ID3D11VideoProcessorInputView> inView;
        if (FAILED(vdev->CreateVideoProcessorInputView(bgra.Get(), venum.Get(), &iv, &inView))) return;
        D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ov = {};
        ov.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
        ComPtr<ID3D11VideoProcessorOutputView> outView;
        if (FAILED(vdev->CreateVideoProcessorOutputView(dst.Get(), venum.Get(), &ov, &outView))) return;
        D3D11_VIDEO_PROCESSOR_STREAM st = {};
        st.Enable = TRUE;
        st.pInputSurface = inView.Get();
        if (FAILED(vctx->VideoProcessorBlt(vproc.Get(), outView.Get(), 0, 1, &st))) return;
        if (enc.encode(dst.Get(), nowMicros(), keyWanted.load())) {
            keyWanted = false;
            nv12Next = (nv12Next + 1) % nv12.size();
        }
    }

    void adapt() {
        double l = loss.exchange(-1);
        if (l < 0) return;
        int floor = std::max(1'500'000, bitrate / 6), next = curBitrate;
        if (l > 0.02) { next = std::max(floor, (int)(curBitrate * 0.75)); cleanReports = 0; }
        else if (l == 0) { if (++cleanReports >= 3) { next = std::min(bitrate, (int)(curBitrate * 1.15)); cleanReports = 0; } }
        else cleanReports = 0;
        if (next != curBitrate) { curBitrate = next; enc.setBitrate(next); }
    }

    // Capture loop: a new frame when the screen changes, the last one again when it's still
    // (some tablet decoders show a frame only once the next one arrives).
    void run() {
        const int frameMs = std::max(1, 1000 / fps);
        auto lastEncode = std::chrono::steady_clock::now();
        while (true) {
            double s = wantScale.exchange(-1);
            if (s > 0 && std::fabs(s - g_scale) > 1e-3) {
                g_scale = s;
                build();
                char b[160];
                snprintf(b, sizeof b, "{\"size\":[%d,%d],\"points\":[%d,%d]}", outW, outH, srcW, srcH);
                info(b);
            }
            adapt();
            DXGI_OUTDUPL_FRAME_INFO fi;
            ComPtr<IDXGIResource> res;
            HRESULT h = dup->AcquireNextFrame(frameMs, &fi, &res);
            if (h == DXGI_ERROR_ACCESS_LOST) { Sleep(50); duplicate(); continue; }
            bool fresh = false;
            if (SUCCEEDED(h)) {
                if (fi.LastPresentTime.QuadPart != 0) {  // 0 means only the pointer moved
                    ComPtr<ID3D11Texture2D> t;
                    if (SUCCEEDED(res.As(&t))) { ctx->CopyResource(bgra.Get(), t.Get()); haveFrame = true; fresh = true; }
                }
                dup->ReleaseFrame();
            } else if (h != DXGI_ERROR_WAIT_TIMEOUT) {
                Sleep(20);
                continue;
            }
            auto now = std::chrono::steady_clock::now();
            auto since = std::chrono::duration_cast<std::chrono::milliseconds>(now - lastEncode).count();
            if ((fresh && since >= frameMs - 1) || since >= 66 || keyWanted) {
                encodeLast();
                lastEncode = now;
            }
        }
    }
};

// ---------------------------------------------------------------- pointer

static std::string base64(const std::vector<uint8_t>& d) {
    static const char* t = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    std::string o;
    size_t i = 0;
    for (; i + 2 < d.size(); i += 3) {
        uint32_t v = (d[i] << 16) | (d[i + 1] << 8) | d[i + 2];
        o += t[v >> 18]; o += t[(v >> 12) & 63]; o += t[(v >> 6) & 63]; o += t[v & 63];
    }
    if (i < d.size()) {
        uint32_t v = d[i] << 16;
        if (i + 1 < d.size()) v |= d[i + 1] << 8;
        o += t[v >> 18]; o += t[(v >> 12) & 63];
        o += i + 1 < d.size() ? t[(v >> 6) & 63] : '=';
        o += '=';
    }
    return o;
}

// Encodes a 32-bit BGRA image as PNG with WIC.
static bool pngOf(int w, int h, const std::vector<uint8_t>& bgra, std::vector<uint8_t>& out) {
    ComPtr<IWICImagingFactory> f;
    if (FAILED(CoCreateInstance(CLSID_WICImagingFactory, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&f)))) return false;
    ComPtr<IStream> stream;
    if (FAILED(CreateStreamOnHGlobal(nullptr, TRUE, &stream))) return false;
    ComPtr<IWICBitmapEncoder> e;
    if (FAILED(f->CreateEncoder(GUID_ContainerFormatPng, nullptr, &e)) || FAILED(e->Initialize(stream.Get(), WICBitmapEncoderNoCache))) return false;
    ComPtr<IWICBitmapFrameEncode> fr;
    if (FAILED(e->CreateNewFrame(&fr, nullptr)) || FAILED(fr->Initialize(nullptr))) return false;
    fr->SetSize(w, h);
    WICPixelFormatGUID fmt = GUID_WICPixelFormat32bppBGRA;
    fr->SetPixelFormat(&fmt);
    if (FAILED(fr->WritePixels(h, w * 4, (UINT)bgra.size(), (BYTE*)bgra.data())) || FAILED(fr->Commit()) || FAILED(e->Commit())) return false;
    HGLOBAL g;
    GetHGlobalFromStream(stream.Get(), &g);
    STATSTG stat;
    stream->Stat(&stat, STATFLAG_NONAME);
    void* p = GlobalLock(g);
    out.assign((uint8_t*)p, (uint8_t*)p + stat.cbSize.LowPart);
    GlobalUnlock(g);
    return true;
}

// Draws a cursor into BGRA pixels. Colour cursors carry alpha; for black-and-white ones (the text
// beam) the cursor is drawn on black and on white and the alpha is worked out from the difference.
static bool cursorPixels(HCURSOR c, int& w, int& h, int& hx, int& hy, std::vector<uint8_t>& px) {
    ICONINFO ii;
    if (!GetIconInfo(c, &ii)) return false;
    BITMAP bm = {};
    bool mono = ii.hbmColor == nullptr;
    GetObject(mono ? ii.hbmMask : ii.hbmColor, sizeof bm, &bm);
    w = bm.bmWidth;
    h = mono ? bm.bmHeight / 2 : bm.bmHeight;
    hx = ii.xHotspot; hy = ii.yHotspot;
    if (ii.hbmColor) DeleteObject(ii.hbmColor);
    if (ii.hbmMask) DeleteObject(ii.hbmMask);
    if (w <= 0 || h <= 0 || w > 256 || h > 256) return false;

    auto draw = [&](uint32_t bg, std::vector<uint8_t>& o) {
        BITMAPINFO bi = {};
        bi.bmiHeader.biSize = sizeof bi.bmiHeader;
        bi.bmiHeader.biWidth = w; bi.bmiHeader.biHeight = -h; bi.bmiHeader.biPlanes = 1; bi.bmiHeader.biBitCount = 32;
        void* bits = nullptr;
        HDC dc = CreateCompatibleDC(nullptr);
        HBITMAP b = CreateDIBSection(dc, &bi, DIB_RGB_COLORS, &bits, nullptr, 0);
        HGDIOBJ old = SelectObject(dc, b);
        for (int i = 0; i < w * h; i++) ((uint32_t*)bits)[i] = bg;
        DrawIconEx(dc, 0, 0, c, w, h, 0, nullptr, DI_NORMAL);
        GdiFlush();
        o.assign((uint8_t*)bits, (uint8_t*)bits + w * h * 4);
        SelectObject(dc, old);
        DeleteObject(b);
        DeleteDC(dc);
    };
    std::vector<uint8_t> blk, wht;
    draw(0x00000000, blk);
    bool hasAlpha = false;
    for (int i = 3; i < (int)blk.size(); i += 4) if (blk[i]) { hasAlpha = true; break; }
    if (hasAlpha) { px = blk; return true; }
    draw(0x00FFFFFF, wht);
    px.assign(w * h * 4, 0);
    for (int i = 0; i < w * h; i++) {
        int a = 255 - (wht[i * 4 + 1] - blk[i * 4 + 1]);
        a = std::clamp(a, 0, 255);
        px[i * 4 + 3] = (uint8_t)a;
        for (int k = 0; k < 3; k++) px[i * 4 + k] = a ? (uint8_t)std::min(255, blk[i * 4 + k] * 255 / a) : 0;
        // A pixel that inverts the screen (black on white, white on black): show it black with a white edge feel.
        if (a == 0 && blk[i * 4 + 1] > 128) { px[i * 4 + 3] = 255; px[i * 4] = px[i * 4 + 1] = px[i * 4 + 2] = 0; }
    }
    return true;
}

static void pointerLoop(RECT r) {
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    POINT last = {-9999, -9999};
    HCURSOR lastCur = nullptr;
    int ticks = 0;
    double W = r.right - r.left, H = r.bottom - r.top;
    while (true) {
        CURSORINFO ci = {sizeof ci};
        if (GetCursorInfo(&ci)) {
            bool shown = (ci.flags & CURSOR_SHOWING) != 0;
            POINT p = ci.ptScreenPos;
            bool inside = shown && p.x >= r.left && p.x < r.right && p.y >= r.top && p.y < r.bottom;
            if (p.x != last.x || p.y != last.y || ticks % 125 == 0) {
                last = p;
                char b[64];
                if (inside) snprintf(b, sizeof b, "{\"x\":%.5f,\"y\":%.5f}", (p.x - r.left) / W, (p.y - r.top) / H);
                else snprintf(b, sizeof b, "{\"x\":-1,\"y\":-1}");
                emitJSON(4, b);
            }
            if (ci.hCursor && (ci.hCursor != lastCur || ticks % 250 == 0)) {
                lastCur = ci.hCursor;
                int w, h, hx, hy;
                std::vector<uint8_t> px, png;
                if (cursorPixels(ci.hCursor, w, h, hx, hy, px) && pngOf(w, h, px, png)) {
                    char b[200];
                    snprintf(b, sizeof b, "\",\"hx\":%.4f,\"hy\":%.4f,\"w\":%.5f,\"h\":%.5f}", (double)hx / w, (double)hy / h, w / W, h / H);
                    emitJSON(5, "{\"img\":\"data:image/png;base64," + base64(png) + b);
                }
            }
        }
        ticks++;
        Sleep(8);
    }
}

// ---------------------------------------------------------------- input

static RECT g_rect;
static bool g_dragging = false;

static void sendMouse(DWORD flags, double x, double y, DWORD data = 0) {
    int vx = GetSystemMetrics(SM_XVIRTUALSCREEN), vy = GetSystemMetrics(SM_YVIRTUALSCREEN);
    int vw = GetSystemMetrics(SM_CXVIRTUALSCREEN), vh = GetSystemMetrics(SM_CYVIRTUALSCREEN);
    double px = g_rect.left + x * (g_rect.right - g_rect.left), py = g_rect.top + y * (g_rect.bottom - g_rect.top);
    INPUT in = {};
    in.type = INPUT_MOUSE;
    in.mi.dx = (LONG)std::lround((px - vx) * 65535.0 / std::max(1, vw - 1));
    in.mi.dy = (LONG)std::lround((py - vy) * 65535.0 / std::max(1, vh - 1));
    in.mi.mouseData = data;
    in.mi.dwFlags = flags | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK | MOUSEEVENTF_MOVE;
    SendInput(1, &in, sizeof in);
}

static void sendKey(WORD vk, bool down, WORD scan = 0, bool unicode = false) {
    INPUT in = {};
    in.type = INPUT_KEYBOARD;
    in.ki.wVk = unicode ? 0 : vk;
    in.ki.wScan = scan;
    in.ki.dwFlags = (down ? 0 : KEYEVENTF_KEYUP) | (unicode ? KEYEVENTF_UNICODE : 0);
    if (!unicode && (vk == VK_LEFT || vk == VK_RIGHT || vk == VK_UP || vk == VK_DOWN || vk == VK_HOME || vk == VK_END ||
                     vk == VK_PRIOR || vk == VK_NEXT || vk == VK_DELETE)) in.ki.dwFlags |= KEYEVENTF_EXTENDEDKEY;
    SendInput(1, &in, sizeof in);
}

static void handleInput(const Msg& m) {
    std::string t = m.str("t");
    bool inRange = m.has("x") && m.has("y") && m.num("x") >= 0 && m.num("x") <= 1 && m.num("y") >= 0 && m.num("y") <= 1;
    double x = m.num("x"), y = m.num("y");
    bool right = m.num("b") == 1;
    if (t == "click" && inRange) {
        sendMouse(0, x, y);
        sendMouse(right ? MOUSEEVENTF_RIGHTDOWN : MOUSEEVENTF_LEFTDOWN, x, y);
        sendMouse(right ? MOUSEEVENTF_RIGHTUP : MOUSEEVENTF_LEFTUP, x, y);
    } else if (t == "down" && inRange) {
        g_dragging = true;
        sendMouse(0, x, y);
        sendMouse(MOUSEEVENTF_LEFTDOWN, x, y);
    } else if (t == "move" && inRange && g_dragging) {
        sendMouse(0, x, y);
    } else if (t == "up" && g_dragging) {
        g_dragging = false;
        sendMouse(MOUSEEVENTF_LEFTUP, inRange ? x : 0.5, inRange ? y : 0.5);
    } else if (t == "wheel" && inRange) {
        // The tablet sends finger travel as a share of the picture; a wheel notch (120) is ~50 px.
        double H = g_rect.bottom - g_rect.top, W = g_rect.right - g_rect.left;
        int dy = (int)std::lround(m.num("dy") * H * 120 / 50), dx = (int)std::lround(-m.num("dx") * W * 120 / 50);
        sendMouse(0, x, y);
        if (dy) sendMouse(MOUSEEVENTF_WHEEL, x, y, (DWORD)dy);
        if (dx) sendMouse(MOUSEEVENTF_HWHEEL, x, y, (DWORD)dx);
    } else if (t == "text") {
        std::string s = m.str("s");
        if (s.size() > 4000) return;
        int n = MultiByteToWideChar(CP_UTF8, 0, s.c_str(), (int)s.size(), nullptr, 0);
        std::wstring ws(n, 0);
        MultiByteToWideChar(CP_UTF8, 0, s.c_str(), (int)s.size(), ws.data(), n);
        for (wchar_t c : ws) {
            if (c == L'\n') { sendKey(VK_RETURN, true); sendKey(VK_RETURN, false); continue; }
            sendKey(0, true, c, true);
            sendKey(0, false, c, true);
        }
    } else if (t == "keycode") {
        static const std::map<std::string, WORD> keys = {
            {"enter", VK_RETURN}, {"tab", VK_TAB}, {"space", VK_SPACE}, {"backspace", VK_BACK}, {"escape", VK_ESCAPE},
            {"left", VK_LEFT}, {"right", VK_RIGHT}, {"up", VK_UP}, {"down", VK_DOWN}, {"delete", VK_DELETE},
            {"home", VK_HOME}, {"end", VK_END}, {"pageup", VK_PRIOR}, {"pagedown", VK_NEXT}};
        auto k = keys.find(m.str("k"));
        if (k != keys.end()) { sendKey(k->second, true); sendKey(k->second, false); }
    }
}

// ---------------------------------------------------------------- virtual monitor

// The device name (\\.\DISPLAYn) of the Virtual Display Driver's monitor, or "" if it isn't installed.
static std::wstring virtualMonitor() {
    DISPLAY_DEVICEW dd = {sizeof dd};
    for (DWORD i = 0; EnumDisplayDevicesW(nullptr, i, &dd, 0); i++, dd.cb = sizeof dd) {
        std::wstring what = dd.DeviceString;
        if (what.find(L"Virtual Display") != std::wstring::npos && (dd.StateFlags & DISPLAY_DEVICE_ATTACHED_TO_DESKTOP)) return dd.DeviceName;
    }
    return L"";
}

// Sets the monitor to w×h, or to the largest mode with the same shape that fits, and returns the
// size it ended up with. The modes come from C:\VirtualDisplayDriver\vdd_settings.xml.
static std::pair<int, int> setMode(const std::wstring& name, int w, int h) {
    DEVMODEW best = {}, dm = {};
    best.dmSize = dm.dmSize = sizeof(DEVMODEW);
    double want = (double)w / h, bestScore = -1;
    for (DWORD i = 0; EnumDisplaySettingsW(name.c_str(), i, &dm); i++) {
        int mw = (int)dm.dmPelsWidth, mh = (int)dm.dmPelsHeight;
        if (mw > w || mh > h) continue;
        double shape = std::fabs((double)mw / mh - want);
        double score = (shape < 0.02 ? 1e9 : 0) + (double)mw * mh;  // same shape first, then bigger
        if (score > bestScore) { bestScore = score; best = dm; }
    }
    if (bestScore < 0) return {w, h};
    best.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT;
    LONG r = ChangeDisplaySettingsExW(name.c_str(), &best, nullptr, CDS_UPDATEREGISTRY, nullptr);
    if (r != DISP_CHANGE_SUCCESSFUL) fprintf(stderr, "virtual monitor: can't set %lux%lu (%ld)\n", best.dmPelsWidth, best.dmPelsHeight, r);
    return {(int)best.dmPelsWidth, (int)best.dmPelsHeight};
}

// ---------------------------------------------------------------- main

static int streamMode(int argc, char** argv) {
    int displayID = 0, fps = 60, bitrate = 8'000'000;
    double maxW = 1920, maxH = 1200;
    bool bitrateSet = false, fpsSet = false;
    int virtW = 0, virtH = 0;
    for (int i = 2; i < argc; i++) {
        std::string a = argv[i];
        auto next = [&]() -> std::string { return i + 1 < argc ? argv[++i] : ""; };
        if (a == "--display") displayID = atoi(next().c_str());
        else if (a == "--fps") { fps = std::clamp(atoi(next().c_str()), 5, 60); fpsSet = true; }
        else if (a == "--bitrate") { bitrate = std::clamp(atoi(next().c_str()), 500'000, 40'000'000); bitrateSet = true; }
        else if (a == "--scale") g_scale = std::clamp(atof(next().c_str()), 0.4, 1.0);
        else if (a == "--max") {
            std::string v = next();
            int w = 0, h = 0;
            if (sscanf(v.c_str(), "%dx%d", &w, &h) == 2 && w >= 320 && h >= 240) { maxW = std::min(w, 3840); maxH = std::min(h, 3840); }
        } else if (a == "--virtual") {
            std::string v = next();
            if (sscanf(v.c_str(), "%dx%d", &virtW, &virtH) != 2) fail("--virtual needs a size like 2560x1600");
        } else if (a == "--audio") {
            // no sound capture on Windows yet
        } else if (a == "--window" || a == "--app") {
            fail("Mirroring a single window isn't available on Windows yet; pick a whole screen.");
        } else fail("unknown option " + a);
    }
    std::wstring virtName;
    if (virtW) {
        // External screen: the Virtual Display Driver's monitor, set to the tablet's size.
        virtName = virtualMonitor();
        if (virtName.empty()) fail("The external screen needs the Virtual Display Driver on this PC. See docs/windows.md.");
        auto got = setMode(virtName, virtW, virtH);
        Sleep(600);  // let Windows settle the new layout before capturing
        maxW = got.first; maxH = got.second;
    }
    if (!fpsSet) fps = 60;
    if (!bitrateSet) bitrate = virtW ? 16'000'000 : 12'000'000;  // the external screen is mostly text: more bits

    auto all = displays();
    if (all.empty()) fail("No screen to capture. Is someone signed in on the PC?");
    const Display* d = nullptr;
    for (auto& x : all) {
        if (!virtName.empty() ? x.name == virtName : (displayID == 0 && x.main) || x.id == displayID) { d = &x; break; }
    }
    if (!d && !virtName.empty()) fail("The virtual monitor isn't part of the desktop. Turn it on in Settings → System → Display.");
    if (!d) d = &all[0];
    g_rect = d->rect;

    static Capture cap;
    cap.start(*d, fps, bitrate, maxW, maxH);
    std::thread(pointerLoop, d->rect).detach();

    // stdin: one JSON object per line
    std::thread([] {
        char buf[8192];
        std::string line;
        while (fgets(buf, sizeof buf, stdin)) {
            line += buf;
            if (line.empty() || line.back() != '\n') continue;
            Msg m;
            if (parseMsg(line, m)) {
                std::string t = m.str("t");
                if (t == "key") cap.keyWanted = true;
                else if (t == "stop") break;
                else if (t == "loss") cap.loss = m.num("f");
                else if (t == "scale") cap.wantScale = std::clamp(m.num("f", 1), 0.4, 1.0);
                else handleInput(m);
            }
            line.clear();
        }
        exit(0);  // EOF: the agent stopped the stream
    }).detach();

    cap.run();
    return 0;
}

int main(int argc, char** argv) {
    _setmode(_fileno(stdout), _O_BINARY);
    // Physical pixels everywhere, so screen rectangles, the pointer and SendInput agree.
    SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    MFStartup(MF_VERSION, MFSTARTUP_LITE);
    std::string mode = argc > 1 ? argv[1] : "";
    if (mode == "list") { listMode(); return 0; }
    if (mode == "stream") return streamMode(argc, argv);
    fprintf(stderr, "usage: tabletdeck-mirror list | stream (--display ID | --virtual WxH) [--max WxH] [--scale S] [--fps N] [--bitrate BPS]\n");
    return 2;
}
