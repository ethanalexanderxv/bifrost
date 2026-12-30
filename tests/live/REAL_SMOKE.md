# Short real API smoke — test branch only

A deliberate run opens at most seven short sessions: three Live models on two transports, plus one GPT-Live-1.2 WebRTC video session. It uses no external tools or backend model, never records audio/video and does not automatically retry. The paid test process is limited to four minutes. A provider may still bill its own minimums.

普通推送只会编译测试客户端及生成、检查模拟麦克风和 H.264 摄像头素材，不读取 API Key。真实测试需要手动 workflow_dispatch，或在本专用测试分支有意推送提交消息 `Run GPT Live real smoke test (paid)`。仅首次运行生效，重跑工作流不会调用付费 API。

The repository secret `OPENAI_LIVE_TEST_KEY` is referenced only by the paid step, which starts a loopback-only gateway pointing at OpenAI. The test client accesses the gateway, not the key. No gateway log, config database or secret is uploaded.

Video encodes two different synthetic solid-color frames at the test client and requires correct spoken identification on the same connection before and after a pause. This proves visual comprehension only if the model answers both correctly. The test is not a physical-camera or public VPS NAT test. Existing fake-upstream tests cover RTP payload equality and replaceTrack behavior.

本分支独立于正式功能分支，后续不把付费 CI 合入上游 Bifrost。