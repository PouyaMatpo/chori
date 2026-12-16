import 'dart:convert';
import 'dart:io';

import 'package:chori_connect/services/update_service.dart';
import 'package:chori_connect/widgets/update_button.dart';
import 'package:crypto/crypto.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  late HttpServer server;
  late Directory dir;
  final payload = List<int>.generate(50000, (i) => i % 251);
  var hash = '';
  final ranges = <String?>[];

  setUp(() async {
    HttpOverrides.global = null;
    hash = sha256.convert(payload).toString();
    ranges.clear();
    dir = await Directory.systemTemp.createTemp('chori-update');
    server = await HttpServer.bind('127.0.0.1', 0);
    server.listen((req) async {
      if (req.uri.path.endsWith('latest.json')) {
        req.response.write(
          jsonEncode({
            'version': '1.10.0',
            'files': {
              'windows': {'name': 'a.exe', 'sha256': hash},
            },
          }),
        );
      } else {
        final range = req.headers.value('range');
        ranges.add(range);
        final from = range == null
            ? 0
            : int.parse(range.split('=')[1].split('-')[0]);
        if (from > 0) req.response.statusCode = 206;
        req.response.add(payload.sublist(from));
      }
      await req.response.close();
    });
  });

  tearDown(() async {
    await server.close(force: true);
    await dir.delete(recursive: true);
  });

  UpdateService service(String version) => UpdateService(
    proxyPort: () => null,
    version: version,
    releasesUrl: 'http://127.0.0.1:${server.port}',
    dir: dir,
    platform: 'windows',
  );

  test('compares versions by number', () {
    expect(UpdateService.isNewer('1.10.0', '1.9.9'), isTrue);
    expect(UpdateService.isNewer('1.0.0', '1.0.0'), isFalse);
    expect(UpdateService.isNewer('1.0.9', '1.1.0'), isFalse);
  });

  test('downloads a newer version and resumes a partial file', () async {
    final part = File('${dir.path}/updates/1.10.0-a.exe.part');
    await part.create(recursive: true);
    await part.writeAsBytes(payload.sublist(0, 20000));
    final s = service('1.9.0');
    await s.check();
    expect(s.ready.value, isTrue);
    expect(ranges, ['bytes=20000-']);
    expect(
      await File('${dir.path}/updates/1.10.0-a.exe').readAsBytes(),
      payload,
    );
  });

  test('rejects a file with the wrong hash', () async {
    hash = 'bad';
    final s = service('1.9.0');
    await s.check();
    expect(s.ready.value, isFalse);
    expect(await Directory('${dir.path}/updates').list().isEmpty, isTrue);
  });

  test('does nothing on the latest version or a local build', () async {
    for (final v in ['1.10.0', '']) {
      final s = service(v);
      await s.check();
      expect(s.ready.value, isFalse);
    }
    expect(ranges, isEmpty);
  });

  testWidgets('shows the button only when an update is ready', (tester) async {
    final ready = ValueNotifier(false);
    var presses = 0;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          bottomNavigationBar: UpdateBar(
            ready: ready,
            onUpdate: () async => presses++,
            child: const SizedBox(height: 60),
          ),
        ),
      ),
    );
    expect(find.text('Update'), findsNothing);
    ready.value = true;
    await tester.pump();
    await tester.tap(find.text('Update'));
    await tester.pump();
    expect(presses, 1);
  });
}
