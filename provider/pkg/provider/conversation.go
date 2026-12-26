package provider

import (
	"fmt"
	"html"
	"strings"
	"time"

	pbempty "github.com/golang/protobuf/ptypes/empty"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	logger "github.com/pulumi/pulumi/sdk/v3/go/common/util/logging"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
	"github.com/slack-go/slack"
)

var DEPRECATION_CHANNEL_NAME_FORMAT = "%s-deleted-%s"

type SlackConversationResource struct {
	config SlackConfig
}

type SlackConversationInput struct {
	Name       string
	Topic      string
	Purpose    string
	IsPrivate  bool
	IsArchived bool
	Members    []string
}

func (i *SlackConversationInput) ToPropertyMap() resource.PropertyMap {
	pm := resource.PropertyMap{}
	pm["name"] = resource.NewPropertyValue(i.Name)
	pm["topic"] = resource.NewPropertyValue(i.Topic)
	pm["purpose"] = resource.NewPropertyValue(i.Purpose)
	pm["isPrivate"] = resource.NewPropertyValue(i.IsPrivate)
	pm["isArchived"] = resource.NewPropertyValue(i.IsArchived)
	pm["members"] = resource.NewPropertyValue(i.Members)

	return pm
}

func (r *SlackConversationResource) ToSlackConversationInput(inputMap resource.PropertyMap) SlackConversationInput {
	input := SlackConversationInput{}

	if inputMap["name"].HasValue() && inputMap["name"].IsString() {
		input.Name = inputMap["name"].StringValue()
	}
	if inputMap["topic"].HasValue() && inputMap["topic"].IsString() {
		input.Topic = inputMap["topic"].StringValue()
	}
	if inputMap["purpose"].HasValue() && inputMap["purpose"].IsString() {
		input.Purpose = inputMap["purpose"].StringValue()
	}
	if inputMap["isPrivate"].HasValue() && inputMap["isPrivate"].IsBool() {
		input.IsPrivate = inputMap["isPrivate"].BoolValue()
	}
	if inputMap["isArchived"].HasValue() && inputMap["isArchived"].IsBool() {
		input.IsArchived = inputMap["isArchived"].BoolValue()
	}
	if inputMap["members"].HasValue() && inputMap["members"].IsArray() {
		for _, m := range inputMap["members"].ArrayValue() {
			if m.HasValue() && m.IsString() {
				input.Members = append(input.Members, m.StringValue())
			}
		}
	}

	return input
}

func (c *SlackConversationResource) Name() string {
	return "slack:index:Conversation"
}

func (c *SlackConversationResource) Configure(config SlackConfig) {
	c.config = config
}

func (c *SlackConversationResource) Diff(req *pulumirpc.DiffRequest) (*pulumirpc.DiffResponse, error) {
	olds, err := plugin.UnmarshalProperties(req.GetOlds(), plugin.MarshalOptions{KeepUnknowns: false, SkipNulls: true})
	if err != nil {
		return nil, err
	}

	news, err := plugin.UnmarshalProperties(req.GetNews(), plugin.MarshalOptions{KeepUnknowns: true, SkipNulls: false})
	if err != nil {
		return nil, err
	}

	diffs := olds["__inputs"].ObjectValue().Diff(news)
	if diffs == nil {
		return &pulumirpc.DiffResponse{
			Changes:             pulumirpc.DiffResponse_DIFF_NONE,
			Replaces:            []string{},
			Stables:             []string{},
			DeleteBeforeReplace: false,
		}, nil
	}

	changes := pulumirpc.DiffResponse_DIFF_NONE
	if diffs.Changed("name") ||
		diffs.Changed("purpose") ||
		diffs.Changed("topic") ||
		diffs.Changed("isPrivate") ||
		diffs.Changed("isArchived") ||
		diffs.Changed("members") {
		changes = pulumirpc.DiffResponse_DIFF_SOME
	}

	return &pulumirpc.DiffResponse{
		Changes:             changes,
		Replaces:            []string{},
		Stables:             []string{},
		DeleteBeforeReplace: false,
	}, nil
}

func (scr *SlackConversationResource) Create(req *pulumirpc.CreateRequest) (*pulumirpc.CreateResponse, error) {
	inputs, err := plugin.UnmarshalProperties(req.GetProperties(), plugin.MarshalOptions{KeepUnknowns: true, SkipNulls: true})
	if err != nil {
		return nil, err
	}

	inputsConversation := scr.ToSlackConversationInput(inputs)
	channelId, err := scr.createConversation(inputsConversation)
	if err != nil {
		return nil, fmt.Errorf("error creating conversation '%s': %s", inputsConversation.Name, err.Error())
	}

	outputStore := resource.PropertyMap{}
	outputStore["__inputs"] = resource.NewObjectProperty(inputs)

	outputProperties, err := plugin.MarshalProperties(
		outputStore,
		plugin.MarshalOptions{},
	)
	if err != nil {
		return nil, err
	}

	return &pulumirpc.CreateResponse{
		Id:         *channelId,
		Properties: outputProperties,
	}, nil
}

func (c *SlackConversationResource) Delete(req *pulumirpc.DeleteRequest) (*pbempty.Empty, error) {
	_, err := c.deleteConversation(req.Id)

	return &pbempty.Empty{}, err
}

func (k *SlackConversationResource) Check(req *pulumirpc.CheckRequest) (*pulumirpc.CheckResponse, error) {
	return &pulumirpc.CheckResponse{Inputs: req.News, Failures: nil}, nil
}

func (k *SlackConversationResource) Update(req *pulumirpc.UpdateRequest) (*pulumirpc.UpdateResponse, error) {
	inputsOld, err := plugin.UnmarshalProperties(req.GetOlds(), plugin.MarshalOptions{KeepUnknowns: true, SkipNulls: true})
	if err != nil {
		return nil, err
	}
	inputsNew, err := plugin.UnmarshalProperties(req.GetNews(), plugin.MarshalOptions{KeepUnknowns: true, SkipNulls: true})
	if err != nil {
		return nil, err
	}

	conversationOld := k.ToSlackConversationInput(inputsOld["__inputs"].ObjectValue())
	conversationNew := k.ToSlackConversationInput(inputsNew)

	err = k.updateConversation(
		req.Id,
		conversationOld,
		conversationNew,
	)
	if err != nil {
		return nil, err
	}

	outputStore := resource.PropertyMap{}
	outputStore["__inputs"] = resource.NewObjectProperty(inputsNew)

	outputProperties, err := plugin.MarshalProperties(
		outputStore,
		plugin.MarshalOptions{KeepUnknowns: true, SkipNulls: true},
	)
	if err != nil {
		return nil, err
	}
	return &pulumirpc.UpdateResponse{
		Properties: outputProperties,
	}, nil
}

// Read refreshes the state of a conversation from Slack (pulumi refresh / pulumi up --refresh
// / pulumi import). This is how drift is detected: whatever differs from the declared inputs
// is written back into the state, so the next diff/update sees the real difference.
func (k *SlackConversationResource) Read(req *pulumirpc.ReadRequest) (*pulumirpc.ReadResponse, error) {
	props, err := plugin.UnmarshalProperties(req.GetProperties(), plugin.MarshalOptions{KeepUnknowns: true, SkipNulls: true})
	if err != nil {
		return nil, err
	}

	channel, liveMembers, err := k.readConversation(req.Id)
	if err != nil {
		// channel_not_found is not treated as "deleted": Slack also returns it when the token
		// can no longer see the channel (e.g. the bot was removed from a private channel), and
		// dropping the resource from the state would make the next update try to create it
		// again. This provider never deletes channels (it renames and archives them), so a
		// real deletion is rare and has to be removed from the state manually.
		return nil, fmt.Errorf("error reading conversation [%s]: %v", req.Id, err)
	}

	var inputs resource.PropertyMap
	if stored, ok := props["__inputs"]; ok && stored.IsObject() {
		inputs = k.mergeLiveState(stored.ObjectValue(), channel, liveMembers)
	} else {
		// pulumi import: there are no declared inputs yet, so the live state is the baseline.
		inputs = (&SlackConversationInput{
			Name:       channel.Name,
			Topic:      channel.Topic.Value,
			Purpose:    channel.Purpose.Value,
			IsPrivate:  channel.IsPrivate,
			IsArchived: channel.IsArchived,
			Members:    liveMembers,
		}).ToPropertyMap()
	}

	marshalOptions := plugin.MarshalOptions{KeepUnknowns: true, SkipNulls: true}
	outputProperties, err := plugin.MarshalProperties(
		resource.PropertyMap{"__inputs": resource.NewObjectProperty(inputs)},
		marshalOptions,
	)
	if err != nil {
		return nil, err
	}
	inputProperties, err := plugin.MarshalProperties(inputs, marshalOptions)
	if err != nil {
		return nil, err
	}

	return &pulumirpc.ReadResponse{
		Id:         req.Id,
		Properties: outputProperties,
		Inputs:     inputProperties,
	}, nil
}

// mergeLiveState returns a copy of the declared inputs where only the values that really
// drifted in Slack were replaced. Untouched values keep the exact representation the user
// declared (e.g. an absent topic stays absent instead of becoming an empty string), which
// avoids spurious diffs after a refresh.
func (k *SlackConversationResource) mergeLiveState(declaredInputs resource.PropertyMap, channel *slack.Channel, liveMembers []string) resource.PropertyMap {
	declared := k.ToSlackConversationInput(declaredInputs)
	merged := declaredInputs.Copy()

	// Slack normalizes names to lower case.
	if !strings.EqualFold(declared.Name, channel.Name) {
		merged["name"] = resource.NewStringProperty(channel.Name)
	}
	if !sameSlackText(declared.Topic, channel.Topic.Value) {
		merged["topic"] = resource.NewStringProperty(channel.Topic.Value)
	}
	if !sameSlackText(declared.Purpose, channel.Purpose.Value) {
		merged["purpose"] = resource.NewStringProperty(channel.Purpose.Value)
	}
	// The channel type (private/public) is not reconciled: only a Slack admin can change it,
	// so the provider could not fix the difference and every update would just fail.
	if declared.IsArchived != channel.IsArchived {
		merged["isArchived"] = resource.NewBoolProperty(channel.IsArchived)
	}

	// Only the members declared in the program are managed. Anyone else in the channel (the
	// user that owns the token, people that joined by themselves) is not drift. Drift is a
	// declared member that is no longer in the channel, so the next update invites it again.
	inChannel := make(map[string]bool, len(liveMembers))
	for _, m := range liveMembers {
		inChannel[m] = true
	}
	stillMembers := []resource.PropertyValue{}
	membersDrifted := false
	for _, m := range declared.Members {
		if inChannel[m] {
			stillMembers = append(stillMembers, resource.NewStringProperty(m))
		} else {
			membersDrifted = true
		}
	}
	if membersDrifted {
		merged["members"] = resource.NewArrayProperty(stillMembers)
	}

	return merged
}

// readConversation returns the live channel and the full list of its members.
func (c *SlackConversationResource) readConversation(channelId string) (*slack.Channel, []string, error) {
	token, err := c.config.getSlackToken()
	if err != nil {
		return nil, nil, err
	}

	api := slack.New(*token)
	channel, err := api.GetConversationInfo(channelId, false)
	if err != nil {
		return nil, nil, err
	}

	var members []string
	cursor := ""
	for {
		page, next, err := api.GetUsersInConversation(&slack.GetUsersInConversationParameters{
			ChannelID: channelId,
			Cursor:    cursor,
			Limit:     200,
		})
		if err != nil {
			return nil, nil, err
		}
		members = append(members, page...)
		if next == "" {
			return channel, members, nil
		}
		cursor = next
	}
}

// Slack API error codes that the provider handles on purpose.
const (
	slackErrAlreadyInChannel = "already_in_channel"
	slackErrNotInChannel     = "not_in_channel"
	slackErrAlreadyArchived  = "already_archived"
	slackErrNotArchived      = "not_archived"
)

// isSlackError reports whether err is the given Slack API error code. slack-go returns the
// code as the error message.
func isSlackError(err error, code string) bool {
	return err != nil && err.Error() == code
}

// sameSlackText compares a declared topic/purpose with the one stored by Slack, which
// HTML-escapes &, < and >.
func sameSlackText(declared, live string) bool {
	return declared == live || declared == html.UnescapeString(live)
}

func (c *SlackConversationResource) updateConversation(
	id string,
	old SlackConversationInput,
	new SlackConversationInput) (err error) {

	if old.IsPrivate != new.IsPrivate {
		return fmt.Errorf("cannot change conversation type (private/public), only admin can do it")
	}

	token, err := c.config.getSlackToken()
	if err != nil {
		return err
	}

	api := slack.New(*token)

	// An archived channel rejects every other change, so it is unarchived before anything
	// else and archived only after everything else.
	if old.IsArchived && !new.IsArchived {
		if err = setArchived(api, id, false); err != nil {
			return err
		}
	}

	if old.Name != new.Name {
		_, err = api.RenameConversation(id, new.Name)
	}
	if err != nil {
		return err
	}

	if old.Topic != new.Topic {
		_, err = api.SetTopicOfConversation(id, new.Topic)
	}
	if err != nil {
		return err
	}

	if old.Purpose != new.Purpose {
		_, err = api.SetPurposeOfConversation(id, new.Purpose)
	}
	if err != nil {
		return err
	}

	// The membership changes below are idempotent: the Pulumi state can be behind the real
	// Slack state (manual changes, or a previous update that failed halfway), so a member we
	// want to add may already be in the channel and a member we want to remove may already be
	// gone. Both cases mean the desired state is already reached.

	// add new users
	for _, member := range new.Members {
		if !findStringInsideArray(old.Members, member) {
			if err = inviteMember(api, id, member); err != nil {
				return fmt.Errorf("cannot add member [%s] to conversation [%s]: %v", member, id, err)
			}
		}
	}

	// remove users
	for _, member := range old.Members {
		if !findStringInsideArray(new.Members, member) {
			if err = kickMember(api, id, member); err != nil {
				return fmt.Errorf("cannot remove member [%s] to conversation [%s]: %v", member, id, err)
			}
		}
	}

	if !old.IsArchived && new.IsArchived {
		if err = setArchived(api, id, true); err != nil {
			return err
		}
	}

	return nil
}

// setArchived archives or unarchives a channel. A channel that is already in the requested
// state is not an error.
func setArchived(api *slack.Client, channelId string, archived bool) error {
	if archived {
		err := api.ArchiveConversation(channelId)
		if isSlackError(err, slackErrAlreadyArchived) {
			logger.V(3).Infof("Channel [%s] is already archived, nothing to do\n", channelId)
			return nil
		}
		return err
	}

	err := api.UnArchiveConversation(channelId)
	if isSlackError(err, slackErrNotArchived) {
		logger.V(3).Infof("Channel [%s] is not archived, nothing to do\n", channelId)
		return nil
	}
	return err
}

// inviteMember adds a user to a channel. A user that is already in the channel is not an error.
func inviteMember(api *slack.Client, channelId, memberId string) error {
	_, err := api.InviteUsersToConversation(channelId, memberId)
	if isSlackError(err, slackErrAlreadyInChannel) {
		logger.V(3).Infof("User [%s] is already in channel [%s], nothing to do\n", memberId, channelId)
		return nil
	}

	return err
}

// kickMember removes a user from a channel. A user that is not in the channel is not an error.
func kickMember(api *slack.Client, channelId, memberId string) error {
	err := api.KickUserFromConversation(channelId, memberId)
	if isSlackError(err, slackErrNotInChannel) {
		logger.V(3).Infof("User [%s] is not in channel [%s], nothing to do\n", memberId, channelId)
		return nil
	}

	return err
}

func (c *SlackConversationResource) createConversation(input SlackConversationInput) (*string, error) {
	token, err := c.config.getSlackToken()
	if err != nil {
		return nil, err
	}

	api := slack.New(*token)
	channel, err := api.CreateConversation(input.Name, input.IsPrivate)
	if err != nil {
		return nil, err
	}
	logger.V(9).Infof("Created channel id [%s] with name [%s]\n", channel.ID, channel.Name)

	for _, memberId := range input.Members {
		// A member that is already in the channel is not an error (see inviteMember).
		if err = inviteMember(api, channel.ID, memberId); err != nil {
			return nil, err
		}
		logger.V(9).Infof("Invited user [%s] to channel id [%s] name [%s]\n", memberId, channel.ID, channel.Name)
	}

	if len(input.Members) == 0 && input.IsPrivate {
		logger.V(3).Infof("No members invited for channel id [%s] with name [%s]\n", channel.ID, input.Name)
	}

	if input.Purpose != "" {
		channel, err = api.SetPurposeOfConversation(channel.ID, input.Purpose)
		if err != nil {
			return nil, err
		}
		logger.V(9).Infof("Set channel purpose id [%s] with [%s]\n", channel.ID, input.Purpose)
	}

	if input.Topic != "" {
		channel, err = api.SetTopicOfConversation(channel.ID, input.Topic)
		if err != nil {
			return nil, err
		}
		logger.V(9).Infof("Set channel topic id [%s] with [%s]\n", channel.ID, input.Topic)
	}

	if input.IsArchived {
		err = setArchived(api, channel.ID, true)
		if err != nil {
			return nil, err
		}
		logger.V(9).Infof("Set channel archive id [%s] with [%t]\n", channel.ID, input.IsArchived)
	}

	return &channel.ID, nil
}

func (c *SlackConversationResource) deleteConversation(channelId string) (*slack.Channel, error) {
	token, err := c.config.getSlackToken()
	if err != nil {
		return nil, err
	}

	api := slack.New(*token)
	channel, err := api.GetConversationInfo(channelId, true)
	if err != nil {
		return nil, fmt.Errorf("error getting conversation information: %v", err)
	}

	deprecatedName := fmt.Sprintf(DEPRECATION_CHANNEL_NAME_FORMAT, channel.Name, time.Now().Format("2006-01-02-15-04-05"))
	channel, err = api.RenameConversation(channelId, deprecatedName)
	if err != nil {
		return nil, fmt.Errorf("error renamming conversation from [%s] to [%s]: %v", channel.Name, deprecatedName, err)
	}

	err = api.ArchiveConversation(channelId)
	if err != nil {
		return nil, fmt.Errorf("error archiving conversation [%s]: %v", deprecatedName, err)
	}

	return channel, err
}
