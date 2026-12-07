"""Idempotent Authentik setup for Join requests. Run inside the server container:

  docker exec -i \
    -e HUB_JOIN_PATH -e JOIN_CAPTCHA_PUBLIC -e JOIN_CAPTCHA_PRIVATE [-e JOIN_CAPTCHA_JS_URL -e JOIN_CAPTCHA_API_URL] \
    authentik-server ak shell < authentik/join.py

NOT TESTED outside a real sign-on. The hub's tests use a stand-in that answers like Authentik's API; nothing here
has been run by them. Run it on a sign-on you can throw away first, walk the page once, and read docs/join-requests.md.

Creates (or updates) one enrollment flow, book-hoard-join, that anyone can open without signing in:
  1 prompt    username, name, email, password twice, and a tick for a passkey. The username is held to the names
              the hub accepts, and a taken username or email is refused in the same words as any other mistake.
  2 bot check a captcha. The keys come from the environment and are never printed.
  3 user      written as INACTIVE under HUB_JOIN_PATH, in no group. They cannot sign in to anything.
  4 mail      a link to the address they gave. The user stays inactive after the link: only Approve changes that.
  5 passkey   only if they ticked it. Reaching this step is also what marks the address as theirs:
              attributes.book_hoard_join = "confirmed". The hub lists a Join request only with that mark.

The hub then shows the person on the Readers page. Approve makes them active and adds them to the Readers' group;
Decline removes them. This script gives nobody access to anything.
"""
import os

from authentik.flows.models import Flow, FlowAuthenticationRequirement, FlowDesignation, FlowStageBinding
from authentik.policies.expression.models import ExpressionPolicy
from authentik.policies.models import PolicyBinding
from authentik.stages.authenticator_webauthn.models import AuthenticatorWebAuthnStage
from authentik.stages.captcha.models import CaptchaStage
from authentik.stages.email.models import EmailStage, EmailTemplates
from authentik.stages.prompt.models import FieldTypes, Prompt, PromptStage
from authentik.stages.user_write.models import UserCreationMode, UserWriteStage

SLUG = os.environ.get("JOIN_FLOW_SLUG", "book-hoard-join")
JOIN_PATH = os.environ.get("HUB_JOIN_PATH", "book-hoard/join").strip().strip("/")
ATTRIBUTE, CONFIRMED = "book_hoard_join", "confirmed"   # the hub reads exactly these


def env(name):
    value = os.environ.get(name, "").strip()
    if not value:
        raise SystemExit(f"missing env {name}")
    return value


def upsert(model, name, **fields):
    obj, _ = model.objects.get_or_create(name=name, defaults=fields)
    for key, value in fields.items():
        setattr(obj, key, value)
    obj.save()
    return obj


if not JOIN_PATH:
    raise SystemExit("HUB_JOIN_PATH is empty")
captcha_public, captcha_private = env("JOIN_CAPTCHA_PUBLIC"), env("JOIN_CAPTCHA_PRIVATE")

flow, _ = Flow.objects.get_or_create(slug=SLUG, defaults=dict(
    name="Ask to join Book Hoard", title="Ask to join Book Hoard", designation=FlowDesignation.ENROLLMENT))
flow.name = flow.title = "Ask to join Book Hoard"
flow.designation = FlowDesignation.ENROLLMENT
flow.authentication = FlowAuthenticationRequirement.REQUIRE_UNAUTHENTICATED
flow.save()

# 1 prompt
FIELDS = [
    ("username", "Username", FieldTypes.USERNAME, True),
    ("name", "Your name", FieldTypes.TEXT, True),
    ("email", "Email", FieldTypes.EMAIL, True),
    ("password", "Password", FieldTypes.PASSWORD, True),
    ("password_repeat", "Password again", FieldTypes.PASSWORD, True),
    ("book_hoard_passkey", "Set up a passkey after the email link", FieldTypes.CHECKBOX, False),
]
prompts = []
for order, (key, label, kind, required) in enumerate(FIELDS):
    prompts.append(upsert(Prompt, f"book-hoard-join-{key}", field_key=key, label=label, type=kind, required=required,
                          placeholder="", order=order * 10))

# The hub accepts a Reader name of lower-case letters, digits and . _ @ - that starts with a letter or digit, at
# most 64 long, with no "..". Anything else is refused here, so that no Join request arrives that Approve must fail.
check = upsert(ExpressionPolicy, "book-hoard-join-check", expression='''
import re
from authentik.core.models import User
data = request.context.get("prompt_data", {})
name = str(data.get("username", ""))
if not re.fullmatch(r"[a-z0-9][a-z0-9._@-]{0,63}", name) or ".." in name:
    ak_message("Use lower-case letters, digits and . _ - for the username.")
    return False
email = str(data.get("email", "")).strip()
if User.objects.filter(username__iexact=name).exists() or User.objects.filter(email__iexact=email).exists():
    ak_message("That username or email cannot be used. Choose another, or sign in if you have an account.")
    return False
return True
''')
prompt = upsert(PromptStage, "book-hoard-join-prompt")
prompt.fields.set(prompts)
prompt.validation_policies.set([check])

# 2 bot check
captcha_fields = dict(public_key=captcha_public, private_key=captcha_private)
if os.environ.get("JOIN_CAPTCHA_JS_URL", "").strip():
    captcha_fields["js_url"] = os.environ["JOIN_CAPTCHA_JS_URL"].strip()
if os.environ.get("JOIN_CAPTCHA_API_URL", "").strip():
    captcha_fields["api_url"] = os.environ["JOIN_CAPTCHA_API_URL"].strip()
captcha = upsert(CaptchaStage, "book-hoard-join-bot-check", **captcha_fields)

# 3 user: always a new one, inactive, under the join path, in no group
write = upsert(UserWriteStage, "book-hoard-join-user", user_creation_mode=UserCreationMode.ALWAYS_CREATE,
               create_users_as_inactive=True, user_path_template=JOIN_PATH, create_users_group=None)

# 4 mail: the sign-on's own mail settings. The link proves the address and nothing more.
mail = upsert(EmailStage, "book-hoard-join-mail", use_global_settings=True, activate_user_on_success=False,
              template=EmailTemplates.ACCOUNT_CONFIRM, subject="Book Hoard: confirm your email")

# 5 passkey, and the mark. The policy runs when the flow reaches this step, which is only after the mailed link.
confirm = upsert(ExpressionPolicy, "book-hoard-join-confirmed", expression=f'''
user = request.context.get("pending_user")
if not user or user.is_active or not user.path.startswith("{JOIN_PATH}"):
    return False
if user.attributes.get("{ATTRIBUTE}") != "{CONFIRMED}":
    user.attributes["{ATTRIBUTE}"] = "{CONFIRMED}"
    user.save()
return bool(request.context.get("prompt_data", {{}}).get("book_hoard_passkey"))
''')
passkey = upsert(AuthenticatorWebAuthnStage, "book-hoard-join-passkey")

for order, stage in ((10, prompt), (20, captcha), (30, write), (40, mail), (50, passkey)):
    binding, _ = FlowStageBinding.objects.get_or_create(target=flow, stage=stage, defaults=dict(order=order))
    binding.order = order
    late = stage is passkey
    binding.evaluate_on_plan, binding.re_evaluate_policies = not late, late
    binding.save()
    if late and not PolicyBinding.objects.filter(target=binding, policy=confirm).exists():
        PolicyBinding.objects.create(target=binding, policy=confirm, order=0)

print(f"flow {SLUG}: /if/flow/{SLUG}/ files a Join request under {JOIN_PATH}")
