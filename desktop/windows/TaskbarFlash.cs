using System.Runtime.InteropServices;

namespace Cage.Windows;

// Flashes a window's taskbar button until the user brings the window to the
// front, for something that needs the user while they work elsewhere.
internal static class TaskbarFlash
{
    [StructLayout(LayoutKind.Sequential)]
    private struct FlashInfo
    {
        public uint Size;
        public IntPtr Window;
        public uint Flags;
        public uint Count;
        public uint Timeout;
    }

    [DllImport("user32.dll")]
    private static extern bool FlashWindowEx(ref FlashInfo info);

    // FLASHW_TRAY | FLASHW_TIMERNOFG: the taskbar button only, until foreground.
    private const uint FlashTray = 0x2, FlashUntilForeground = 0xC;

    public static bool Start(IntPtr window)
    {
        if (window == IntPtr.Zero) return false;
        var info = new FlashInfo
        {
            Size = (uint)Marshal.SizeOf<FlashInfo>(),
            Window = window,
            Flags = FlashTray | FlashUntilForeground,
            Count = uint.MaxValue,
            Timeout = 0,
        };
        // The result is the window's previous state, not success.
        FlashWindowEx(ref info);
        return true;
    }
}
