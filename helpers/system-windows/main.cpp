// tabletdeck-system: the Windows agent's helper for things Go can't reach without WinRT or COM.
//
//   tabletdeck-system now [--art]              what's playing (Windows media sessions), as JSON
//   tabletdeck-system media <cmd> [player]     playpause | next | previous
//   tabletdeck-system seek <player> <seconds>
//   tabletdeck-system volume                   output and microphone level, as JSON
//   tabletdeck-system volume set <0-100> | up | down | mute | micmute
//   tabletdeck-system icon <AppID> <out.png>   an app's icon (an AppID from Get-StartApps), 128 px PNG
//
// Every answer is one line of JSON on stdout; failures are {"error":"..."} with exit code 1.
// Music comes from Windows' media sessions (SMTC), which Spotify, browsers and most players
// publish, so no player needs its own code.

#define NOMINMAX
#include <windows.h>
#include <mmdeviceapi.h>
#include <endpointvolume.h>
#include <shobjidl.h>
#include <wincodec.h>

#include <winrt/Windows.Foundation.h>
#include <winrt/Windows.Foundation.Collections.h>
#include <winrt/Windows.Media.Control.h>
#include <winrt/Windows.Storage.Streams.h>
#include <winrt/Windows.Security.Cryptography.h>

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cwctype>
#include <string>
#include <vector>

#pragma comment(lib, "windowsapp")
#pragma comment(lib, "ole32")
#pragma comment(lib, "user32")
#pragma comment(lib, "shell32")
#pragma comment(lib, "gdi32")
#pragma comment(lib, "windowscodecs")

using namespace winrt;
using namespace Windows::Media::Control;

// ---------- JSON output ----------

static std::string utf8(std::wstring_view w) {
  if (w.empty()) return {};
  int n = WideCharToMultiByte(CP_UTF8, 0, w.data(), (int)w.size(), nullptr, 0, nullptr, nullptr);
  std::string s(n, '\0');
  WideCharToMultiByte(CP_UTF8, 0, w.data(), (int)w.size(), s.data(), n, nullptr, nullptr);
  return s;
}

static std::string q(std::string_view s) {
  std::string o = "\"";
  for (unsigned char c : s) {
    switch (c) {
      case '"': o += "\\\""; break;
      case '\\': o += "\\\\"; break;
      case '\n': o += "\\n"; break;
      case '\r': o += "\\r"; break;
      case '\t': o += "\\t"; break;
      default:
        if (c < 0x20) { char b[8]; snprintf(b, sizeof b, "\\u%04x", c); o += b; }
        else o += (char)c;
    }
  }
  return o + "\"";
}
static std::string q(std::wstring_view w) { return q(utf8(w)); }

static int fail(const std::string& msg) {
  printf("{\"error\":%s}\n", q(msg).c_str());
  return 1;
}

static std::string num(double v) {
  char b[64];
  snprintf(b, sizeof b, "%.3f", v);
  return b;
}

// ---------- media sessions ----------

static std::wstring lower(std::wstring s) {
  std::transform(s.begin(), s.end(), s.begin(), [](wchar_t c) { return (wchar_t)towlower(c); });
  return s;
}

// playerName turns a session's app id into the name the tablet shows.
static std::wstring playerName(const std::wstring& id) {
  std::wstring l = lower(id);
  struct { const wchar_t* key; const wchar_t* name; } known[] = {
      {L"spotify", L"Spotify"},          {L"chrome", L"Google Chrome"},  {L"msedge", L"Microsoft Edge"},
      {L"brave", L"Brave Browser"},      {L"vivaldi", L"Vivaldi"},       {L"opera", L"Opera"},
      {L"firefox", L"Firefox"},          {L"308046b0af4a39cb", L"Firefox"}, {L"zunemusic", L"Media Player"},
      {L"zunevideo", L"Films & TV"},     {L"vlc", L"VLC"},               {L"itunes", L"iTunes"},
      {L"applemusic", L"Apple Music"},   {L"tidal", L"TIDAL"},           {L"deezer", L"Deezer"},
      {L"amazonmusic", L"Amazon Music"}, {L"foobar", L"foobar2000"},     {L"musicbee", L"MusicBee"},
  };
  for (auto& k : known)
    if (l.find(k.key) != std::wstring::npos) return k.name;
  std::wstring n = id;
  if (auto bang = n.find(L'!'); bang != std::wstring::npos) n = n.substr(0, bang);
  if (auto us = n.find(L'_'); us != std::wstring::npos) n = n.substr(0, us);
  if (auto slash = n.find_last_of(L"\\/"); slash != std::wstring::npos) n = n.substr(slash + 1);
  if (n.size() > 4 && lower(n.substr(n.size() - 4)) == L".exe") n = n.substr(0, n.size() - 4);
  if (auto dot = n.find_last_of(L'.'); dot != std::wstring::npos) n = n.substr(dot + 1);
  return n;
}

// pickSession: the named player's session if given, else a playing one, else the current one.
static GlobalSystemMediaTransportControlsSession pickSession(GlobalSystemMediaTransportControlsSessionManager const& mgr,
                                                            const std::wstring& player) {
  auto sessions = mgr.GetSessions();
  if (!player.empty())
    for (auto const& s : sessions)
      if (playerName(std::wstring(s.SourceAppUserModelId())) == player) return s;
  for (auto const& s : sessions)
    if (s.GetPlaybackInfo().PlaybackStatus() == GlobalSystemMediaTransportControlsSessionPlaybackStatus::Playing) return s;
  if (auto cur = mgr.GetCurrentSession()) return cur;
  return sessions.Size() ? sessions.GetAt(0) : nullptr;
}

static std::string base64(Windows::Storage::Streams::IBuffer const& buf) {
  return utf8(Windows::Security::Cryptography::CryptographicBuffer::EncodeToBase64String(buf));
}

static std::string coverArt(Windows::Storage::Streams::IRandomAccessStreamReference const& ref) {
  if (!ref) return {};
  try {
    auto stream = ref.OpenReadAsync().get();
    uint64_t size = stream.Size();
    if (size == 0 || size > 700000) return {};
    Windows::Storage::Streams::Buffer buf((uint32_t)size);
    auto got = stream.ReadAsync(buf, (uint32_t)size, Windows::Storage::Streams::InputStreamOptions::None).get();
    std::wstring type(stream.ContentType());
    if (type.empty() || type.find(L"image/") != 0) type = L"image/png";
    return "data:" + utf8(type) + ";base64," + base64(got);
  } catch (...) {
    return {};
  }
}

static int nowPlaying(bool withArt) {
  auto mgr = GlobalSystemMediaTransportControlsSessionManager::RequestAsync().get();
  auto s = pickSession(mgr, L"");
  if (!s) {
    printf("{}\n");
    return 0;
  }
  std::wstring player = playerName(std::wstring(s.SourceAppUserModelId()));
  auto info = s.GetPlaybackInfo();
  const char* state = "stopped";
  switch (info.PlaybackStatus()) {
    case GlobalSystemMediaTransportControlsSessionPlaybackStatus::Playing: state = "playing"; break;
    case GlobalSystemMediaTransportControlsSessionPlaybackStatus::Paused: state = "paused"; break;
    case GlobalSystemMediaTransportControlsSessionPlaybackStatus::Changing: state = "playing"; break;
    default: break;
  }
  GlobalSystemMediaTransportControlsSessionMediaProperties props{nullptr};
  try { props = s.TryGetMediaPropertiesAsync().get(); } catch (...) {}

  auto tl = s.GetTimelineProperties();
  double dur = std::chrono::duration<double>(tl.EndTime() - tl.StartTime()).count();
  double pos = std::chrono::duration<double>(tl.Position() - tl.StartTime()).count();
  // The position is a snapshot from LastUpdatedTime; move it on while playing.
  if (info.PlaybackStatus() == GlobalSystemMediaTransportControlsSessionPlaybackStatus::Playing) {
    auto since = winrt::clock::now() - tl.LastUpdatedTime();
    double add = std::chrono::duration<double>(since).count();
    if (add > 0 && add < 24 * 3600) pos += add;
  }
  if (dur > 0 && pos > dur) pos = dur;
  if (pos < 0) pos = 0;

  std::string o = "{\"player\":" + q(player) + ",\"state\":\"" + state + "\"";
  if (props) {
    std::wstring title(props.Title()), artist(props.Artist()), album(props.AlbumTitle());
    if (artist.empty()) artist = std::wstring(props.AlbumArtist());
    o += ",\"title\":" + q(title) + ",\"artist\":" + q(artist) + ",\"album\":" + q(album);
    if (withArt) {
      std::string art = coverArt(props.Thumbnail());
      if (!art.empty()) o += ",\"art\":" + q(art);
    }
  }
  if (dur > 0) o += ",\"duration\":" + num(dur) + ",\"position\":" + num(pos);
  o += "}";
  printf("%s\n", o.c_str());
  return 0;
}

static void mediaKey(WORD vk) {
  INPUT in[2] = {};
  in[0].type = in[1].type = INPUT_KEYBOARD;
  in[0].ki.wVk = in[1].ki.wVk = vk;
  in[1].ki.dwFlags = KEYEVENTF_KEYUP;
  SendInput(2, in, sizeof(INPUT));
}

static int media(const std::wstring& cmd, const std::wstring& player) {
  auto mgr = GlobalSystemMediaTransportControlsSessionManager::RequestAsync().get();
  auto s = pickSession(mgr, player);
  bool ok = false;
  if (s) {
    if (cmd == L"playpause") ok = s.TryTogglePlayPauseAsync().get();
    else if (cmd == L"next") ok = s.TrySkipNextAsync().get();
    else if (cmd == L"previous") ok = s.TrySkipPreviousAsync().get();
    else return fail("unknown media command");
  }
  if (!ok) {
    // No session took it: press the keyboard's media key, which the active player usually handles.
    mediaKey(cmd == L"playpause" ? VK_MEDIA_PLAY_PAUSE : cmd == L"next" ? VK_MEDIA_NEXT_TRACK : VK_MEDIA_PREV_TRACK);
  }
  printf("{\"ok\":true}\n");
  return 0;
}

static int seek(const std::wstring& player, double seconds) {
  auto mgr = GlobalSystemMediaTransportControlsSessionManager::RequestAsync().get();
  auto s = pickSession(mgr, player);
  if (!s) return fail("nothing is playing");
  auto tl = s.GetTimelineProperties();
  auto target = tl.StartTime() + std::chrono::duration_cast<Windows::Foundation::TimeSpan>(std::chrono::duration<double>(seconds));
  if (!s.TryChangePlaybackPositionAsync(target.count()).get())
    return fail(utf8(playerName(std::wstring(s.SourceAppUserModelId()))) + " can't jump to a position");
  printf("{\"ok\":true}\n");
  return 0;
}

// ---------- volume (Core Audio) ----------

static com_ptr<IAudioEndpointVolume> endpoint(EDataFlow flow) {
  com_ptr<IMMDeviceEnumerator> en;
  if (FAILED(CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, __uuidof(IMMDeviceEnumerator), en.put_void())))
    return nullptr;
  com_ptr<IMMDevice> dev;
  if (FAILED(en->GetDefaultAudioEndpoint(flow, eMultimedia, dev.put()))) return nullptr;
  com_ptr<IAudioEndpointVolume> vol;
  if (FAILED(dev->Activate(__uuidof(IAudioEndpointVolume), CLSCTX_ALL, nullptr, vol.put_void()))) return nullptr;
  return vol;
}

static int level(com_ptr<IAudioEndpointVolume> const& v, BOOL* muted) {
  float f = 0;
  v->GetMasterVolumeLevelScalar(&f);
  v->GetMute(muted);
  return (int)(f * 100 + 0.5f);
}

static int volume(const std::vector<std::wstring>& args) {
  auto out = endpoint(eRender);
  auto mic = endpoint(eCapture);
  if (!out) return fail("no audio output device");
  if (args.size() >= 1) {
    const std::wstring& a = args[0];
    BOOL m = FALSE;
    int cur = level(out, &m);
    if (a == L"set" && args.size() >= 2) {
      int v = std::clamp(_wtoi(args[1].c_str()), 0, 100);
      out->SetMasterVolumeLevelScalar(v / 100.0f, nullptr);
    } else if (a == L"up" || a == L"down") {
      int v = std::clamp(cur + (a == L"up" ? 6 : -6), 0, 100);
      out->SetMasterVolumeLevelScalar(v / 100.0f, nullptr);
      if (m && a == L"up") out->SetMute(FALSE, nullptr);
    } else if (a == L"mute") {
      out->SetMute(!m, nullptr);
    } else if (a == L"micmute") {
      if (!mic) return fail("no microphone");
      BOOL mm = FALSE;
      mic->GetMute(&mm);
      mic->SetMute(!mm, nullptr);
    } else {
      return fail("unknown volume command");
    }
  }
  BOOL om = FALSE, mm = FALSE;
  int o = level(out, &om), in = mic ? level(mic, &mm) : 0;
  // A muted microphone reads as level 0, the way the Mac reports it.
  if (mm) in = 0;
  printf("{\"output\":%d,\"input\":%d,\"muted\":%s,\"micMuted\":%s}\n", o, in, om ? "true" : "false", mm ? "true" : "false");
  return 0;
}

// ---------- app icons ----------

static int icon(const std::wstring& appId, const std::wstring& out) {
  com_ptr<IShellItemImageFactory> f;
  std::wstring path = L"shell:AppsFolder\\" + appId;
  if (FAILED(SHCreateItemFromParsingName(path.c_str(), nullptr, __uuidof(IShellItemImageFactory), f.put_void())))
    return fail("app not found");
  HBITMAP bmp = nullptr;
  if (FAILED(f->GetImage(SIZE{128, 128}, SIIGBF_ICONONLY | SIIGBF_BIGGERSIZEOK, &bmp)) || !bmp) return fail("no icon");
  com_ptr<IWICImagingFactory> wic;
  com_ptr<IWICBitmap> wb;
  com_ptr<IWICStream> stream;
  com_ptr<IWICBitmapEncoder> enc;
  com_ptr<IWICBitmapFrameEncode> frame;
  UINT w = 0, h = 0;
  WICPixelFormatGUID fmt = GUID_WICPixelFormat32bppBGRA;
  bool ok = SUCCEEDED(CoCreateInstance(CLSID_WICImagingFactory, nullptr, CLSCTX_INPROC_SERVER, __uuidof(IWICImagingFactory), wic.put_void())) &&
            SUCCEEDED(wic->CreateBitmapFromHBITMAP(bmp, nullptr, WICBitmapUseAlpha, wb.put())) &&
            SUCCEEDED(wb->GetSize(&w, &h)) &&
            SUCCEEDED(wic->CreateStream(stream.put())) &&
            SUCCEEDED(stream->InitializeFromFilename(out.c_str(), GENERIC_WRITE)) &&
            SUCCEEDED(wic->CreateEncoder(GUID_ContainerFormatPng, nullptr, enc.put())) &&
            SUCCEEDED(enc->Initialize(stream.get(), WICBitmapEncoderNoCache)) &&
            SUCCEEDED(enc->CreateNewFrame(frame.put(), nullptr)) &&
            SUCCEEDED(frame->Initialize(nullptr)) &&
            SUCCEEDED(frame->SetSize(w, h)) &&
            SUCCEEDED(frame->SetPixelFormat(&fmt)) &&
            SUCCEEDED(frame->WriteSource(wb.get(), nullptr)) &&
            SUCCEEDED(frame->Commit()) &&
            SUCCEEDED(enc->Commit());
  DeleteObject(bmp);
  if (!ok) return fail("couldn't save the icon");
  printf("{\"ok\":true}\n");
  return 0;
}

// ---------- main ----------

int wmain(int argc, wchar_t** argv) {
  SetConsoleOutputCP(CP_UTF8);
  std::vector<std::wstring> a(argv + 1, argv + argc);
  if (a.empty()) return fail("usage: tabletdeck-system now|media|seek|volume|icon");
  // The shell's icon extraction wants a single-threaded apartment; WinRT's blocking .get() needs a multi-threaded one.
  try {
    init_apartment(a[0] == L"icon" ? apartment_type::single_threaded : apartment_type::multi_threaded);
  } catch (...) {
  }
  try {
    if (a[0] == L"icon" && a.size() >= 3) return icon(a[1], a[2]);
    if (a[0] == L"now") return nowPlaying(a.size() > 1 && a[1] == L"--art");
    if (a[0] == L"media" && a.size() >= 2) return media(a[1], a.size() > 2 ? a[2] : L"");
    if (a[0] == L"seek" && a.size() >= 3) return seek(a[1], _wtof(a[2].c_str()));
    if (a[0] == L"volume") return volume(std::vector<std::wstring>(a.begin() + 1, a.end()));
  } catch (hresult_error const& e) {
    return fail(utf8(e.message()));
  } catch (std::exception const& e) {
    return fail(e.what());
  }
  return fail("unknown command");
}
