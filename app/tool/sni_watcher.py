#!/usr/bin/env python3
"""A minimal StatusNotifierWatcher for headless tray checks (CI).

  python3 tool/sni_watcher.py OUT.json

Owns org.kde.StatusNotifierWatcher on the session bus like a desktop panel
would, accepts the app's RegisterStatusNotifierItem and writes what the item
exposes (its bus name, object path and a few StatusNotifierItem properties)
to OUT.json. Needs python3-dbus and python3-gi.
"""
import json
import sys

import dbus
import dbus.service
from dbus.mainloop.glib import DBusGMainLoop
from gi.repository import GLib

WATCHER = 'org.kde.StatusNotifierWatcher'
ITEM = 'org.kde.StatusNotifierItem'
PROPS = 'org.freedesktop.DBus.Properties'

out_path = sys.argv[1]


class Watcher(dbus.service.Object):
    def __init__(self, bus):
        super().__init__(bus, '/StatusNotifierWatcher')
        self.bus = bus
        self.items = []

    @dbus.service.method(WATCHER, in_signature='s', out_signature='', sender_keyword='sender')
    def RegisterStatusNotifierItem(self, service, sender=None):
        # The item is either a bus name (path /StatusNotifierItem) or an object path on the sender.
        name, path = (sender, service) if service.startswith('/') else (service, '/StatusNotifierItem')
        self.items.append(name + path)
        self.StatusNotifierItemRegistered(name + path)
        GLib.timeout_add(500, self.describe, name, path)

    @dbus.service.method(WATCHER, in_signature='s', out_signature='')
    def RegisterStatusNotifierHost(self, service):
        pass

    @dbus.service.signal(WATCHER, signature='s')
    def StatusNotifierItemRegistered(self, service):
        pass

    @dbus.service.signal(WATCHER, signature='')
    def StatusNotifierHostRegistered(self):
        pass

    @dbus.service.method(PROPS, in_signature='ss', out_signature='v')
    def Get(self, interface, prop):
        return self.GetAll(interface)[prop]

    @dbus.service.method(PROPS, in_signature='s', out_signature='a{sv}')
    def GetAll(self, interface):
        return {
            'RegisteredStatusNotifierItems': dbus.Array(self.items, signature='s'),
            'IsStatusNotifierHostRegistered': dbus.Boolean(True),
            'ProtocolVersion': dbus.Int32(0),
        }

    def describe(self, name, path):
        info = {'service': name, 'path': path}
        try:
            props = self.bus.get_object(name, path).GetAll(ITEM, dbus_interface=PROPS)
            for key in ('Id', 'Title', 'Status', 'IconName', 'Menu'):
                if key in props:
                    info[key] = str(props[key])
            pixmaps = props.get('IconPixmap', [])
            info['IconPixmapSizes'] = [f'{int(w)}x{int(h)}' for w, h, _ in pixmaps]
        except dbus.DBusException as e:
            info['error'] = e.get_dbus_name()
        with open(out_path, 'w') as f:
            json.dump(info, f)
        print('tray item:', json.dumps(info), flush=True)
        return False


def main():
    DBusGMainLoop(set_as_default=True)
    bus = dbus.SessionBus()
    name = dbus.service.BusName(WATCHER, bus, do_not_queue=True)
    watcher = Watcher(bus)
    print('watcher ready', flush=True)
    GLib.MainLoop().run()


if __name__ == '__main__':
    main()
