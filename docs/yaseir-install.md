# تثبيت Jabali مع تعديلات يسير

فرع [yaseir](https://github.com/ThejacobienDev/jabali-panel/tree/yaseir) هو مصدر Jabali المعدّل ليسير. يحتوي المستودع على محرك Jabali وتعديلاته فقط؛ تثبيت Yaseir Core وYPanel وWHMCS وربطها وإعداد الهوية والتفويض يتم بصورة منفصلة. لا يثبت هذا الدليل أن المنصة المتكاملة تعمل بمجرد تثبيت Jabali.

## تثبيت جديد من نسخة محددة

الخطوات التالية مخصصة **لخادم Debian 13 جديد ومخصص للتجربة**، بصلاحيات root واتصال إنترنت، وليست لتحويل خادم مستخدم. تؤثر عملية التثبيت في خدمات الخادم وإعداداته. المثال يثبت الالتزام `95d49ee6afd395f77fbce494c0eb9b1b668500da`؛ حدّث هذه القيمة فقط بعد مراجعة واختبار الالتزام البديل. لم يُتحقق من التثبيت الجديد كاملاً في هذا الدليل.

نفّذ الأوامر من جلسة root، بعد توفير Git وBash:

```bash
git clone --branch yaseir https://github.com/ThejacobienDev/jabali-panel.git /root/jabali-yaseir-install
cd /root/jabali-yaseir-install
git checkout --detach 95d49ee6afd395f77fbce494c0eb9b1b668500da
git rev-parse HEAD
```

تأكد أن الناتج هو الالتزام المذكور تماماً، ثم شغّل المثبت من النسخة نفسها:

```bash
env JABALI_REPO_URL=https://github.com/ThejacobienDev/jabali-panel.git \
    JABALI_REPO_BRANCH=yaseir \
    JABALI_INSTALL_COMMIT=95d49ee6afd395f77fbce494c0eb9b1b668500da \
    bash ./install.sh
```

يحدد `JABALI_INSTALL_COMMIT` الالتزام للمثبت، فيما يحدد المتغيران الآخران المستودع والفرع اللذين يُجلب منهما. دونهما يعود المثبت افتراضياً إلى مستودع Jabali الأصلي وفرع `main`، وقد يتبع الإصدار المستقر الأصلي. يجب أن يبقى الالتزام متاحاً في الفورك. لا تستخدم مثبت Jabali الأصلي أو إصداراً ثنائياً جاهزاً بدلاً من هذه النسخة وتتوقع وجود تعديلات يسير.

بعد التثبيت افحص النسخة والخدمات؛ تطابق Git وحده لا يثبت نجاح البناء أو تسجيل الدخول أو الربط:

```bash
git -C /opt/jabali-panel rev-parse HEAD
git -C /opt/jabali-panel status --short --branch
systemctl status jabali-panel jabali-agent --no-pager
```

تحقق كذلك من الوصول إلى اللوحة ومن الوظائف والتكاملات المطلوبة على الخادم الفعلي. أسماء الخدمات قد تختلف بحسب إعداد الخادم؛ راجع مخرجات المثبت عند تعذر العثور عليها.

## التحديثات وحماية التعديلات

لا تشغّل `jabali update` الأصلي أو تثبيتاً فوقياً من upstream لتحديث نسخة يسير. يحمي هذا الفرع مسارات التحديث الأصلية في نسخ يسير، لكن الحماية ليست بديلاً عن مراجعة مصدر أي إجراء تحديث آخر أو مجدول. ادمج تحديثات [المستودع الأصلي](https://github.com/shukiv/jabali-panel) في فرع تكامل، عالج التعارضات واختبر التعديلات والمهاجرات، ثم حدّث فرع `yaseir` بعد المراجعة. نشر الناتج على خادم قائم يحتاج خطة متوافقة معه واختباراً قبل التنفيذ؛ لا يطبّق تحديث الفرع التغييرات تلقائياً على الخادم.

تحسين التعليق القادم من upstream مؤجل في هذا الفرع؛ راجع [بيان التأجيل](yaseir-suspension-deferral.md) قبل الاعتماد عليه.

## فحص تثبيت قائم

تحويل تثبيت Jabali قائم إلى نسخة يسير لم يُختبر كإجراء عام. لا تشغّل المثبت أعلاه على خادم قائم اعتماداً على هذا الدليل. يمكن جمع المعلومات التالية دون تعديل الخدمات أو قاعدة البيانات:

```bash
git -C /opt/jabali-panel status --short --branch
git -C /opt/jabali-panel rev-parse HEAD
git -C /opt/jabali-panel remote -v
git ls-remote https://github.com/ThejacobienDev/jabali-panel.git refs/heads/yaseir
systemctl status jabali-panel jabali-agent --no-pager
```

قد لا يوجد checkout في هذا المسار أو قد لا يطابق البرنامج العامل. قارن الالتزام والتعديلات المحلية وإصدار قاعدة البيانات والخدمات مع نسخة يسير في نسخة عمل منفصلة، ثم اختبر خطة الدمج والمهاجرات على خادم تجربة مماثل قبل اتخاذ قرار النشر. احرص على عدم نسخ مخرجات قد تحتوي بيانات اعتماد إلى سجلات أو مستودعات عامة.
