# Reducing false wakes with openWakeWord verifiers

A custom wake word can fire on similar sounds. A trained verifier gives openWakeWord a second scoring stage inside `predict()` for controller-side wake detection. Stock wake words, device-side detection and barge-in are unchanged.

**Only install trusted verifiers.** Loading a Python pickle can execute arbitrary code with the controller's privileges. Restrict write access to the model directory. A local administrator must install the pickle directly. The dashboard accepts ONNX models only.

1. Locate `oww_models/` beside the controller's SQLite database (`DB_PATH`). Select the custom model using its absolute path.
2. For `hey_clara.onnx`, place the matching trained verifier in the same directory as `hey_clara.verifier.pkl`. Use regular files. Symlinks are ignored. For replacements, finish copying to a temporary file before renaming it into place.
3. Reconnect each affected Echo or restart the controller to acquire the model again. To disable verification, remove the pickle and reconnect. Running models do not watch the directory.

The controller-wide environment variable `OWW_VERIFIER_THRESHOLD` controls when the base score triggers verification. The default is `0.3`. Lower values send more candidates to the verifier. Use a finite number from `0` through `1`. Invalid values log a warning and use the default. Restart the controller after changing its environment. The configured wake threshold still applies to the resulting score.

If construction fails with a verifier, the controller logs the path and retries ordinary wake detection. Reconnecting with the same settings reuses that fallback. Replace the failed file and reconnect to retry verification. A controller restart also clears the cache.
