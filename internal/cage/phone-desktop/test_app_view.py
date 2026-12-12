"""Offline checks for the phone view of a plugin desktop application (Codex, Antigravity...).

Run from this folder: python3 -m unittest test_app_view
"""
import importlib.util
import json
import math
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest
from unittest.mock import Mock, patch

import control

INSTANCE = '0123456789abcdef01234567'


def load_view_module():
    pil = types.ModuleType('PIL')
    pil.Image = types.SimpleNamespace(Resampling=types.SimpleNamespace(LANCZOS=1))
    xlib = types.ModuleType('Xlib')
    xlib.X = types.SimpleNamespace(AnyPropertyType=0, IsViewable=2, ZPixmap=2, KeyPress=2, KeyRelease=3,
                                   ButtonPress=4, ButtonRelease=5, MotionNotify=6)
    xlib.XK = types.SimpleNamespace(string_to_keysym=lambda name: 1)
    xlib.Xutil = types.SimpleNamespace(PMinSize=1)
    xlib.display = types.SimpleNamespace(Display=Mock)
    xlib.error = types.SimpleNamespace(XError=Exception)
    xlib_ext = types.ModuleType('Xlib.ext')
    xlib_ext.composite = types.SimpleNamespace(RedirectAutomatic=0)
    xlib_ext.xtest = types.SimpleNamespace(fake_input=Mock())
    path = Path(__file__).resolve().with_name('view.py')
    spec = importlib.util.spec_from_file_location('phone_desktop_app_view_test', path)
    module = importlib.util.module_from_spec(spec)
    with patch.dict(sys.modules, {'PIL': pil, 'Xlib': xlib, 'Xlib.ext': xlib_ext}):
        spec.loader.exec_module(module)
    return module


class AppViewTests(unittest.TestCase):
    def setUp(self):
        self.view = load_view_module()

    def test_without_app_the_view_keeps_claude_desktop_paths(self):
        with patch.dict(os.environ, {'PHONE_APP': ''}):
            self.assertEqual(self.view.app_instance(), '')
            self.assertEqual(self.view.session_dir(), Path('/run/desktop-session'))
            self.assertEqual(self.view.input_socket(), Path.home() / '.cache/input-method/input.sock')

    def test_app_uses_its_own_runtime_and_input_method(self):
        with patch.dict(os.environ, {'PHONE_APP': INSTANCE}):
            self.assertEqual(self.view.session_dir(), Path('/run/desktop-' + INSTANCE))
            self.assertEqual(self.view.input_socket(),
                             Path.home() / '.local/share/desktop-apps' / INSTANCE / 'input/.cache/input-method/input.sock')

    def test_invalid_app_instance_is_refused(self):
        for value in ('../desktop-session', 'ABCDEF0123456789abcdef01', INSTANCE + '0'):
            with patch.dict(os.environ, {'PHONE_APP': value}), self.assertRaises(self.view.Failure) as caught:
                self.view.session_dir()
            self.assertEqual(caught.exception.status, 400)

    def test_app_process_matches_only_the_application_service(self):
        with tempfile.TemporaryDirectory() as root:
            proc = Path(root)
            (proc / '41').mkdir()
            (proc / '41' / 'cgroup').write_text(f'0::/system.slice/desktop-{INSTANCE}.service\n')
            (proc / '42').mkdir()
            (proc / '42' / 'cgroup').write_text('0::/system.slice/desktop-session.service\n')
            (proc / '43').mkdir()
            # A unit whose name only starts with the instance is another unit.
            (proc / '43' / 'cgroup').write_text(f'0::/system.slice/desktop-{INSTANCE}.service-x/app\n')
            (proc / '44').mkdir()
            (proc / '44' / 'cgroup').write_text(f'0::/system.slice/desktop-{INSTANCE}.service/app.scope\n')
            self.assertTrue(self.view.app_process(41, INSTANCE, proc))
            self.assertFalse(self.view.app_process(42, INSTANCE, proc))
            self.assertFalse(self.view.app_process(43, INSTANCE, proc))
            self.assertTrue(self.view.app_process(44, INSTANCE, proc))
            self.assertFalse(self.view.app_process(45, INSTANCE, proc))

    def make_view(self, app):
        view = self.view.View.__new__(self.view.View)
        view.app = app
        view.conn = Mock()
        view.values = lambda win, name: [os.getpid()]
        return view

    def window(self, wm_class):
        win = Mock()
        win.get_attributes.return_value = types.SimpleNamespace(map_state=2)
        win.get_wm_class.return_value = wm_class
        return win

    def test_app_role_follows_the_service_not_the_window_class(self):
        view = self.make_view(INSTANCE)
        with patch.object(self.view, 'app_process', return_value=True) as inside:
            self.assertEqual(view.role(self.window(('codex', 'Codex'))), 'desktop')
            inside.assert_called_once_with(os.getpid(), INSTANCE)
        with patch.object(self.view, 'app_process', return_value=False):
            # A Claude window on the application's display is still refused.
            self.assertEqual(view.role(self.window(('claude', 'Claude'))), '')

    def test_claude_view_still_requires_the_claude_executable(self):
        view = self.make_view('')
        with patch.object(self.view, 'app_process', return_value=True) as inside:
            self.assertEqual(view.role(self.window(('claude', 'Claude'))), '')
            inside.assert_not_called()

    def test_layout_names_the_held_application(self):
        # The computer's resize script looks for the instance in this record.
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            view = self.make_view(INSTANCE)
            view.root = Mock()
            view.root.get_geometry.return_value = types.SimpleNamespace(width=2000, height=1400)
            view.values = lambda win, name: []
            view.pixels, view.size, view.scale, view.requested_scale, view.dynamic_scale = None, (390, 640), 2, 2, False
            with patch.object(self.view, 'layout_file', root / 'layout.json'), \
                    patch.object(self.view, 'session_dir', return_value=root), \
                    patch.object(self.view, 'display_size') as resized:
                view.fit_display()
            layout = json.loads((root / 'layout.json').read_text())
            self.assertEqual(layout['app'], INSTANCE)
            self.assertEqual((layout['width'], layout['height']), (2000, 1400))
            # A fixed-density display grows to the application's layout (800 logical wide).
            resized.assert_called_once_with(1600, 2626)
            self.assertIn('"app": "' + INSTANCE + '"', (root / 'layout.json').read_text())

    def test_application_keeps_a_desktop_layout_on_a_phone(self):
        geometry = self.view.app_geometry
        # Portrait phone at 3x: the window is 800 logical pixels wide, drawn
        # into the phone's own 1170 pixels at a lower density.
        scale, pixels = geometry((390, 640), 3, 2, True)
        self.assertEqual(scale, 1.453125)
        self.assertEqual(pixels, (1163, 1908))
        self.assertGreaterEqual(pixels[0] / scale, 800)
        self.assertLessEqual(pixels[0], 1170)
        # Landscape: the height decides (600 logical), aspect ratio kept.
        scale, pixels = geometry((844, 390), 3, 2, True)
        self.assertGreaterEqual(pixels[1] / scale, 600)
        self.assertAlmostEqual(pixels[0] / pixels[1], 844 / 390, places=2)
        # A phone already larger than the minimum keeps its own size and density.
        self.assertEqual(geometry((1024, 768), 2, 2, True), (2, (2048, 1536)))
        # Low-density phones: the density stays readable and the display grows.
        scale, pixels = geometry((390, 640), 1, 2, True)
        self.assertEqual(scale, .75)
        self.assertEqual(pixels, (600, 985))
        # Without a settings manager the density is fixed and the display grows.
        self.assertEqual(geometry((390, 640), 3, 2, False), (2, (1600, 2626)))

    def test_dynamic_density_is_lowered_for_the_application(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            view = self.make_view(INSTANCE)
            view.root = Mock()
            view.root.get_geometry.return_value = types.SimpleNamespace(width=2560, height=1600)
            view.values = lambda win, name: []
            view.pixels, view.size, view.scale, view.requested_scale, view.dynamic_scale = None, (390, 640), 2, 3, True
            with patch.object(self.view, 'layout_file', root / 'layout.json'), \
                    patch.object(self.view, 'session_dir', return_value=root), \
                    patch.object(self.view, 'set_display_scale') as density, \
                    patch.object(self.view, 'display_size') as resized:
                view.fit_display()
            density.assert_called_once_with(1.453125)
            resized.assert_called_once_with(1163, 1908)
            self.assertEqual(json.loads((root / 'layout.json').read_text())['scale'], 2)

    def test_application_minimum_size_is_never_lowered(self):
        view = self.make_view(INSTANCE)
        view.pixels = (1163, 1908)
        win = Mock()
        view.fit_window(win, types.SimpleNamespace(width=1440, height=1887))
        win.set_wm_normal_hints.assert_not_called()
        win.get_wm_normal_hints.assert_not_called()


    # The two plugin applications as their installed releases declare them:
    # Codex (/usr/bin/chatgpt, Electron) allows no window under 480x600 logical
    # pixels and switches layout at 768; Antigravity (Electron, frameless)
    # allows none under 500x400. Each account has an instance of its own.
    APPS = {
        'codex': {'minimum': (480, 600), 'class': ('chatgpt', 'ChatGPT'), 'instances': (INSTANCE, 'aaaaaaaaaaaaaaaaaaaaaaaa')},
        'antigravity': {'minimum': (500, 400), 'class': ('antigravity', 'Antigravity'), 'instances': ('bbbbbbbbbbbbbbbbbbbbbbbb', 'cccccccccccccccccccccccc')},
    }
    PHONES = [((390, 640), 3), ((360, 740), 2), ((412, 915), 2.625), ((844, 390), 3), ((390, 640), 1), ((240, 160), 1), ((1440, 1600), 8)]

    def test_every_application_gets_its_desktop_layout_on_every_phone(self):
        for name, app in self.APPS.items():
            for size, ratio in self.PHONES:
                for dynamic in (True, False):
                    with self.subTest(app=name, phone=size, ratio=ratio, dynamic=dynamic):
                        scale, pixels = self.view.app_geometry(size, ratio, 2, dynamic)
                        logical = (pixels[0] / scale, pixels[1] / scale)
                        # Wide enough for the side bar, and never under the app's own minimum,
                        # so no window is ever larger than its display or squeezed.
                        self.assertGreaterEqual(logical[0], 800)
                        self.assertGreaterEqual(logical[1], 600)
                        self.assertGreaterEqual(logical[0], app['minimum'][0])
                        self.assertGreaterEqual(logical[1], app['minimum'][1])
                        self.assertGreaterEqual(scale, .75)
                        self.assertLessEqual(max(pixels), 8192)
                        # The phone's aspect ratio is kept, so the picture fills the phone.
                        self.assertAlmostEqual(pixels[0] / pixels[1], size[0] / size[1], delta=.01)
                        if dynamic and ratio * min(size[0] / 800, size[1] / 600, 1) >= .75:
                            # Drawn into the phone's own pixels, not scaled down.
                            self.assertLessEqual(pixels[0], math.ceil(size[0] * ratio) + 1)

    def test_every_application_instance_is_shown_whole_and_tappable(self):
        for name, app in self.APPS.items():
            for instance in app['instances']:
                with self.subTest(app=name, instance=instance), patch.dict(os.environ, {'PHONE_APP': instance}):
                    self.assertEqual(self.view.session_dir(), Path('/run/desktop-' + instance))
                    view = self.make_view(instance)
                    view.size, view.requested_scale = (390, 640), 3
                    scale, view.pixels = self.view.app_geometry(view.size, 3, 2, True)
                    # Openbox keeps the window maximized to the display; its
                    # minimum is below it, so nothing is clipped or relaxed.
                    hints_px = tuple(math.ceil(v * scale) for v in app['minimum'])
                    self.assertTrue(hints_px[0] <= view.pixels[0] and hints_px[1] <= view.pixels[1])
                    win = Mock()
                    win.get_wm_class.return_value = app['class']
                    window = types.SimpleNamespace(width=view.pixels[0], height=view.pixels[1])
                    view.fit_window(win, window)
                    win.set_wm_normal_hints.assert_not_called()
                    # A tap near the phone's left edge lands in the window's
                    # left 15% — where the side bar is.
                    ratio, left, top = self.view.fitted_window(view.size, window)
                    x = (20 - left) / ratio
                    self.assertLess(x / scale, 800 * .15)
                    self.assertGreaterEqual(x, 0)
                    # The whole window fits the phone.
                    self.assertLessEqual(window.width * ratio, 390 + 1e-6)
                    self.assertLessEqual(window.height * ratio, 640 + 1e-6)

    def test_an_application_that_ignores_resizing_is_still_shown_whole(self):
        # A window that keeps a larger size of its own (refuses the WM's size)
        # is captured whole and scaled into the phone; its hints are untouched.
        view = self.make_view(self.APPS['antigravity']['instances'][0])
        view.size, view.requested_scale = (390, 640), 3
        scale, view.pixels = self.view.app_geometry(view.size, 3, 2, True)
        window = types.SimpleNamespace(width=2560, height=1600)
        win = Mock()
        view.fit_window(win, window)
        win.set_wm_normal_hints.assert_not_called()
        ratio, left, top = self.view.fitted_window(view.size, window)
        self.assertAlmostEqual(window.width * ratio, 390)
        self.assertGreaterEqual(top, 0)


class AppControlTests(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.TemporaryDirectory()
        self.addCleanup(self.root.cleanup)
        self.sessions = Path(self.root.name)
        patcher = patch.object(control, 'SESSIONS', self.sessions)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.record = self.sessions / 'owner'
        self.calls = []
        self.states = {}

    def command(self, *args, timeout=10):
        self.calls.append(args)
        if args[:2] == ('systemctl', 'show'):
            unit, prop = args[2], args[4]
            if prop == 'MainPID':
                return b'4242\n'
            return self.states.get(unit, b'inactive') + b'\n'
        return b''

    def app_runtime(self, display='12'):
        runtime = self.sessions / ('desktop-' + INSTANCE)
        runtime.mkdir()
        (runtime / 'keyring-ready').touch()
        (runtime / 'display').write_text(display + '\n')
        return runtime

    def launch(self, request, links=None):
        links = links or {'/proc/4242/ns/net': 'net:[1]', '/proc/1/ns/net': 'net:[1]'}
        user = types.SimpleNamespace(pw_dir='/home/cage', pw_name='cage', pw_gid=1000)
        with patch.object(control, 'command', self.command), patch.object(control.pwd, 'getpwnam', return_value=user), \
                patch.object(control.os, 'readlink', side_effect=lambda path: links[path]):
            control.launch(request, self.record)
        return [call for call in self.calls if call[0] == 'systemd-run']

    def request(self, **extra):
        return {'id': '01234567-89ab-cdef-0123-456789abcdef', 'width': 390, 'height': 640, **extra}

    def test_app_field_is_validated(self):
        self.assertEqual(control.app_instance({}), '')
        self.assertEqual(control.app_instance({'app': ''}), '')
        self.assertEqual(control.app_instance({'app': INSTANCE}), INSTANCE)
        for value in ('desktop-session', INSTANCE.upper(), 12, ['x']):
            with self.assertRaises(control.Failure) as caught:
                control.app_instance({'app': value})
            self.assertEqual(caught.exception.status, 400)

    def test_app_that_is_not_running_is_a_precondition_failure(self):
        self.app_runtime()
        with self.assertRaises(control.Failure) as caught:
            self.launch(self.request(app=INSTANCE))
        self.assertEqual(caught.exception.status, 412)
        self.assertFalse(self.record.exists())

    def test_app_without_display_record_is_not_ready(self):
        runtime = self.app_runtime(display='x')
        self.states['desktop-' + INSTANCE + '.service'] = b'active'
        with self.assertRaises(control.Failure) as caught:
            self.launch(self.request(app=INSTANCE))
        self.assertEqual(caught.exception.status, 412)
        (runtime / 'keyring-ready').unlink()
        (runtime / 'display').write_text('12\n')
        with self.assertRaises(control.Failure):
            self.launch(self.request(app=INSTANCE))

    def test_app_view_binds_to_the_application_display(self):
        runtime = self.app_runtime()
        self.states['desktop-' + INSTANCE + '.service'] = b'active'
        runs = self.launch(self.request(app=INSTANCE))
        self.assertEqual(len(runs), 1)
        args = runs[0]
        self.assertIn('--property=BindsTo=desktop-' + INSTANCE + '.service', args)
        self.assertIn('--property=ReadWritePaths=' + str(runtime), args)
        self.assertIn('--setenv=PHONE_APP=' + INSTANCE, args)
        self.assertIn('--setenv=PHONE_DISPLAY=12', args)
        self.assertFalse(any('NetworkNamespacePath' in arg for arg in args))
        self.assertFalse(any('desktop-session' in arg for arg in args))
        self.assertEqual(json.loads(self.record.read_text()),
                         {'id': self.request()['id'], 'mode': 'shared', 'app': INSTANCE})

    def test_app_with_its_own_network_is_joined(self):
        self.app_runtime()
        self.states['desktop-' + INSTANCE + '.service'] = b'active'
        runs = self.launch(self.request(app=INSTANCE), {'/proc/4242/ns/net': 'net:[2]', '/proc/1/ns/net': 'net:[1]'})
        self.assertIn('--property=NetworkNamespacePath=/proc/4242/ns/net', runs[0])

    def test_switching_from_claude_desktop_relaunches_the_view(self):
        self.app_runtime()
        self.states['desktop-' + INSTANCE + '.service'] = b'active'
        self.states[control.UNIT] = b'active'
        self.record.write_text(json.dumps({'id': self.request()['id'], 'mode': 'shared'}))
        runs = self.launch(self.request(app=INSTANCE))
        self.assertEqual(len(runs), 1)
        self.assertIn(('systemctl', 'stop', control.UNIT), self.calls)
        # The same application again keeps the running view.
        self.calls.clear()
        self.assertEqual(self.launch(self.request(app=INSTANCE)), [])

    def test_claude_desktop_request_is_unchanged(self):
        runtime = self.sessions / 'desktop-session'
        runtime.mkdir()
        (runtime / 'keyring-ready').touch()
        self.states['desktop-session.service'] = b'active'
        with patch.object(control, 'Path', side_effect=lambda value: Path(value) if value != '/usr/bin/claude-desktop'
                          else types.SimpleNamespace(is_file=lambda: True)):
            runs = self.launch(self.request())
        args = runs[0]
        self.assertIn('--property=BindsTo=desktop-session.service', args)
        self.assertIn('--property=ReadWritePaths=' + str(runtime), args)
        self.assertFalse(any('PHONE_APP' in arg or 'PHONE_DISPLAY' in arg for arg in args))
        self.assertEqual(json.loads(self.record.read_text()), {'id': self.request()['id'], 'mode': 'shared'})


if __name__ == '__main__':
    unittest.main()
