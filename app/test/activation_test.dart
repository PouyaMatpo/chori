import 'dart:convert';
import 'dart:io';

import 'package:chori_connect/main.dart';
import 'package:chori_connect/models/models.dart';
import 'package:chori_connect/services/activation.dart';
import 'package:chori_connect/services/app_storage.dart';
import 'package:chori_connect/services/core_client.dart';
import 'package:chori_connect/theme/app_theme.dart';
import 'package:chori_connect/widgets/activation_gate.dart';
import 'package:chori_connect/widgets/config_sheet.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

const _code = '0123456789abcdef0123456789abcdef';
const _links = ActivationData(
  code: _code,
  cloudflare: 'vless://new',
  fastly: 'vmess://new',
);

class _FakeService extends ActivationService {
  _FakeService({
    this.saved,
    this.failure,
    this.checkFailure,
    this.fetched = _links,
  });
  ActivationData? saved;
  ActivationFailure? failure;
  ActivationFailure? checkFailure;
  ActivationData fetched;

  @override
  Future<ActivationData?> load() async => saved;
  @override
  Future<void> save(ActivationData data) async => saved = data;
  @override
  Future<void> clear() async => saved = null;
  @override
  Future<ActivationData> fetch(String rawCode) async {
    final f = failure;
    if (f != null) throw ActivationException(f);
    return fetched;
  }

  @override
  Future<ActivationData> checkStatus(String rawCode) async {
    final f = checkFailure ?? failure;
    if (f != null) throw ActivationException(f);
    return fetched;
  }
}

Widget _app(ActivationService service, AppStorage storage) => MaterialApp(
  home: ActivationGate(
    service: service,
    storage: storage,
    child: const Scaffold(body: Text('HOME')),
  ),
);

void main() {
  tearDown(() {
    ActiveConfigs.current = null;
    ActiveConfigs.disabled = false;
  });

  test('resolve maps preset tokens and keeps custom links', () {
    expect(ActiveConfigs.resolve(kCloudflareMainConfigUri), '');
    ActiveConfigs.current = _links;
    expect(ActiveConfigs.resolve(kCloudflareMainConfigUri), 'vless://new');
    expect(ActiveConfigs.resolve(kFastlyMainConfigUri), 'vmess://new');
    expect(ActiveConfigs.resolve('trojan://mine'), 'trojan://mine');
  });

  test('normalizeCode accepts 8-char readable and legacy 32-char hex codes', () {
    expect(ActivationService.normalizeCode(' k7m9p2xq '), 'K7M9P2XQ');
    expect(ActivationService.normalizeCode('k7m9-p2xq'), 'K7M9P2XQ');
    expect(ActivationService.normalizeCode('  ${_code.toUpperCase()} '), _code);
    // Rejects ambiguous 0/1/I/O in 8-char codes and wrong lengths.
    expect(ActivationService.normalizeCode('07M9P2XQ'), isNull);
    expect(ActivationService.normalizeCode('17M9P2XQ'), isNull);
    expect(ActivationService.normalizeCode('I7M9P2XQ'), isNull);
    expect(ActivationService.normalizeCode('O7M9P2XQ'), isNull);
    expect(ActivationService.normalizeCode('K7M9P2X'), isNull);
  });

  test('fetch follows the Apps Script redirect and saves', () async {
    // Widget tests replace HttpClient with a fake one. Use the real one here.
    final fake = HttpOverrides.current;
    HttpOverrides.global = null;
    addTearDown(() => HttpOverrides.global = fake);
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));
    server.listen((req) async {
      if (req.method == 'POST') {
        final body = jsonDecode(await utf8.decoder.bind(req).join());
        expect(body['code'], _code);
        req.response.statusCode = 302;
        req.response.headers.set('location', '/result');
      } else {
        req.response.write(jsonEncode({'ok': true, 'cloudflare': 'vless://a'}));
      }
      await req.response.close();
    });
    final dir = await Directory.systemTemp.createTemp('chori_activation');
    addTearDown(() => dir.delete(recursive: true));
    final service = ActivationService(
      url: 'http://127.0.0.1:${server.port}/exec',
      file: File('${dir.path}/activation.json'),
    );
    final data = await service.fetch('  ${_code.toUpperCase()} ');
    expect(data.cloudflare, 'vless://a');
    await service.save(data);
    expect((await service.load())?.code, _code);
    await service.clear();
    expect(await service.load(), isNull);
  });

  test('fetch normalizes 8-char readable codes to uppercase', () async {
    final fake = HttpOverrides.current;
    HttpOverrides.global = null;
    addTearDown(() => HttpOverrides.global = fake);
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));
    server.listen((req) async {
      final body = jsonDecode(await utf8.decoder.bind(req).join());
      expect(body['code'], 'K7M9P2XQ');
      req.response.write(jsonEncode({'ok': true, 'cloudflare': 'vless://b'}));
      await req.response.close();
    });
    final service = ActivationService(
      url: 'http://127.0.0.1:${server.port}/exec',
    );
    final data = await service.fetch(' k7m9p2xq ');
    expect(data.code, 'K7M9P2XQ');
    expect(data.cloudflare, 'vless://b');
  });

  testWidgets('wrong code stays on the code screen', (tester) async {
    final service = _FakeService(failure: ActivationFailure.invalid);
    await tester.pumpWidget(_app(service, MemoryAppStorage()));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'bad');
    await tester.tap(find.text('Continue'));
    await tester.pumpAndSettle();
    expect(find.text('HOME'), findsNothing);
    expect(find.textContaining('not valid'), findsOneWidget);
  });

  testWidgets('good code opens the app', (tester) async {
    final service = _FakeService();
    await tester.pumpWidget(_app(service, MemoryAppStorage()));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), _code);
    await tester.tap(find.text('Continue'));
    await tester.pumpAndSettle();
    expect(find.text('HOME'), findsOneWidget);
    expect(ActiveConfigs.current?.cloudflare, 'vless://new');
    expect(service.saved?.needsScanReset, isFalse);
  });

  for (final failure in ActivationFailure.values) {
    testWidgets('activated app still opens when refresh fails: $failure', (
      tester,
    ) async {
      final service = _FakeService(saved: _links, failure: failure);
      await tester.pumpWidget(_app(service, MemoryAppStorage()));
      await tester.pumpAndSettle();
      expect(find.text('HOME'), findsOneWidget);
      expect(service.saved, isNotNull);
    });
  }

  testWidgets('changed links are saved for the next launch', (tester) async {
    final service = _FakeService(
      saved: const ActivationData(code: _code, cloudflare: 'vless://old'),
    );
    await tester.pumpWidget(_app(service, MemoryAppStorage()));
    await tester.pumpAndSettle();
    expect(ActiveConfigs.current?.cloudflare, 'vless://old');
    expect(service.saved?.cloudflare, 'vless://new');
    expect(service.saved?.needsScanReset, isTrue);
  });

  testWidgets('pressing Connect when disabled shows message and blocks connect', (
    tester,
  ) async {
    final fakeHttp = HttpOverrides.current;
    HttpOverrides.global = null;
    addTearDown(() => HttpOverrides.global = fakeHttp);

    int connectCalls = 0;
    final server = await tester.runAsync(
      () => HttpServer.bind(InternetAddress.loopbackIPv4, 0),
    );
    if (server == null) fail('failed to bind mock server');
    server.idleTimeout = null;
    HttpResponse? sseResp;
    server.listen((req) async {
      if (req.uri.path == '/api/events') {
        req.response.statusCode = HttpStatus.ok;
        req.response.headers.set('content-type', 'text/event-stream');
        req.response.bufferOutput = false;
        sseResp = req.response;
        req.response.write(': ok\n\n');
        await req.response.flush();
        return;
      }
      if (req.uri.path == '/api/status') {
        req.response
          ..statusCode = HttpStatus.ok
          ..headers.contentType = ContentType.json
          ..write(jsonEncode({'connected': false, 'platform': 'windows'}))
          ..close();
        return;
      }
      if (req.uri.path == '/api/connect') {
        connectCalls++;
        req.response
          ..statusCode = HttpStatus.ok
          ..headers.contentType = ContentType.json
          ..write(
            jsonEncode({
              'connected': true,
              'mode': 'local_proxy',
              'activeChainId': 'cdn-1',
              'httpPort': 2020,
              'socksPort': 2020,
              'allowLan': true,
              'platform': 'windows',
            }),
          )
          ..close();
        return;
      }
      req.response
        ..statusCode = HttpStatus.ok
        ..headers.contentType = ContentType.json
        ..write('{}')
        ..close();
    });

    final client = CoreClient(DaemonEndpoint(port: server.port, token: 'tok'));
    const cdnItem = ProxyChainItem(
      index: 1,
      label: 'Cloudflare · 192.0.2.1',
      hop: ConfigNode(
        id: 'cdn-1',
        protocol: 'vless',
        remark: 'Cloudflare · 192.0.2.1',
        address: '192.0.2.1',
        port: 443,
        rawUri: 'vless://11111111-1111-4111-8111-111111111111@192.0.2.1:443',
      ),
      hopDelayMs: 40,
      chainDelayMs: 80,
      speedBytesPerSec: 2048 * 1024,
      testedAt: 1,
    );
    final storage = MemoryAppStorage(
      const AppStateData(
        cdnItems: [cdnItem],
        selectedCdnId: 'cdn-1',
        selectedRouteMode: RouteMode.cdn,
      ),
    );
    final service = _FakeService(
      saved: _links,
      checkFailure: ActivationFailure.disabled,
    );
    ActiveConfigs.current = _links;

    await tester.binding.setSurfaceSize(const Size(420, 760));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(
      MaterialApp(
        theme: ChoriTheme.build(Brightness.dark),
        home: HomeScreen(
          storage: storage,
          clientOverride: client,
          activationService: service,
        ),
      ),
    );
    for (int i = 0; i < 40; i++) {
      await tester.pump(const Duration(milliseconds: 20));
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 20)),
      );
      await tester.pump();
      if (find.text('Not connected').evaluate().isNotEmpty && sseResp != null) {
        break;
      }
    }

    // 1. Disabled user sees message and core connect is never called.
    await tester.tap(find.byKey(const ValueKey('power_connect_button')));
    await tester.pumpAndSettle();
    expect(
      find.text('Your user is disabled. Message the channel admin.'),
      findsOneWidget,
    );
    expect(connectCalls, 0);

    // 2. Re-enabled user connects normally.
    service.checkFailure = null;
    await tester.tap(find.byKey(const ValueKey('power_connect_button')));
    for (int i = 0; i < 40; i++) {
      await tester.pump(const Duration(milliseconds: 20));
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 20)),
      );
      await tester.pump();
      if (connectCalls > 0 && find.text('Connected').evaluate().isNotEmpty) {
        break;
      }
    }
    expect(connectCalls, 1);
    expect(find.text('Connected'), findsOneWidget);

    await tester.pumpWidget(const SizedBox.shrink());
    await tester.runAsync(() async {
      client.dispose();
      await server.close(force: true);
    });
  });

  testWidgets('refresh updates account name without swapping links mid-session', (
    tester,
  ) async {
    final service = _FakeService(
      saved: const ActivationData(
        code: _code,
        name: 'Old Name',
        cloudflare: 'vless://old',
      ),
      fetched: const ActivationData(
        code: _code,
        name: 'Alice Doe',
        cloudflare: 'vless://new',
      ),
    );
    await tester.pumpWidget(_app(service, MemoryAppStorage()));
    await tester.pumpAndSettle();
    expect(ActiveConfigs.current?.cloudflare, 'vless://old');
    expect(ActiveConfigs.current?.name, 'Alice Doe');
    expect(ActiveConfigs.nameNotifier.value, 'Alice Doe');
    expect(service.saved?.name, 'Alice Doe');
  });

  testWidgets('SettingsPage shows single Account card with name on left and updates live', (
    tester,
  ) async {
    ActiveConfigs.current = const ActivationData(
      code: _code,
      name: '',
      cloudflare: 'vless://new',
    );
    await tester.pumpWidget(
      MaterialApp(
        theme: ChoriTheme.build(Brightness.dark),
        home: Scaffold(
          body: SettingsPage(
            settings: const AppSettingsData(),
            onSave: (_, {bool immediate = true}) {},
            onChangeCode: () {},
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('Account'), findsNWidgets(2));
    expect(find.text('Use a different code'), findsNothing);
    expect(find.text('Name'), findsNothing);
    expect(find.byKey(const ValueKey('account_logout_row')), findsOneWidget);

    ActiveConfigs.updateName('  Alice Doe  ');
    await tester.pumpAndSettle();

    expect(find.text('Account'), findsOneWidget);
    expect(find.text('Alice Doe'), findsOneWidget);
  });

  testWidgets('tapping Account card logs out, clears account, and returns to code page', (
    tester,
  ) async {
    final fakeHttp = HttpOverrides.current;
    HttpOverrides.global = null;
    addTearDown(() => HttpOverrides.global = fakeHttp);

    final server = await tester.runAsync(
      () => HttpServer.bind(InternetAddress.loopbackIPv4, 0),
    );
    if (server == null) fail('failed to bind mock server');
    server.idleTimeout = null;
    HttpResponse? sseResp;
    server.listen((req) async {
      if (req.uri.path == '/api/events') {
        req.response.statusCode = HttpStatus.ok;
        req.response.headers.set('content-type', 'text/event-stream');
        req.response.bufferOutput = false;
        sseResp = req.response;
        req.response.write(': ok\n\n');
        await req.response.flush();
        return;
      }
      if (req.uri.path == '/api/status') {
        req.response
          ..statusCode = HttpStatus.ok
          ..headers.contentType = ContentType.json
          ..write(jsonEncode({'connected': false, 'platform': 'windows'}))
          ..close();
        return;
      }
      req.response
        ..statusCode = HttpStatus.ok
        ..headers.contentType = ContentType.json
        ..write('{}')
        ..close();
    });

    final client = CoreClient(DaemonEndpoint(port: server.port, token: 'tok'));
    final storage = MemoryAppStorage();
    const initial = ActivationData(
      code: _code,
      name: 'Alice Doe',
      cloudflare: 'vless://new',
    );
    final service = _FakeService(saved: initial, fetched: initial);

    await tester.binding.setSurfaceSize(const Size(420, 760));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(
      MaterialApp(
        theme: ChoriTheme.build(Brightness.dark),
        home: ActivationGate(
          service: service,
          storage: storage,
          child: HomeScreen(
            storage: storage,
            clientOverride: client,
            activationService: service,
          ),
        ),
      ),
    );
    for (int i = 0; i < 40; i++) {
      await tester.pump(const Duration(milliseconds: 20));
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 20)),
      );
      await tester.pump();
      if (find.text('Not connected').evaluate().isNotEmpty && sseResp != null) {
        break;
      }
    }

    await tester.tap(find.text('Settings'));
    await tester.pumpAndSettle();

    expect(find.text('Alice Doe'), findsOneWidget);
    expect(find.text('Use a different code'), findsNothing);

    await tester.tap(find.byKey(const ValueKey('account_logout_row')));
    await tester.pumpAndSettle();

    expect(find.text('Log out?'), findsOneWidget);
    expect(find.text('Log out'), findsOneWidget);
    expect(find.text('Remove code'), findsNothing);

    await tester.tap(find.text('Log out'));
    for (int i = 0; i < 40; i++) {
      await tester.pump(const Duration(milliseconds: 20));
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 20)),
      );
      await tester.pump();
      if (find.text('Enter your code').evaluate().isNotEmpty) {
        break;
      }
    }

    expect(find.text('Enter your code'), findsOneWidget);
    expect(service.saved, isNull);
    expect(ActiveConfigs.current, isNull);

    await tester.pumpWidget(const SizedBox.shrink());
    await tester.runAsync(() async {
      client.dispose();
      await server.close(force: true);
    });
  });
}
